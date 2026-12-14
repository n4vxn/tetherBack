#include <notify.h>
#include <poll.h>

#include "tetherbackd.h"

const uint8_t kMagic[4] = {'C', 'B', 'N', '1'};
int g_usb_port = DEFAULT_USB_PORT;
int g_http_port = DEFAULT_HTTP_PORT;
int g_socks_port = DEFAULT_SOCKS_PORT;
int g_usb_fd = -1;
unsigned long g_usb_epoch = 0;
pthread_mutex_t g_usb_lock = PTHREAD_MUTEX_INITIALIZER;
pthread_mutex_t g_streams_lock = PTHREAD_MUTEX_INITIALIZER;
pthread_mutex_t g_log_lock = PTHREAD_MUTEX_INITIALIZER;
struct stream *g_streams = NULL;
uint32_t g_next_stream = 1;
volatile sig_atomic_t g_running = 1;
char g_state_dir[PATH_MAX];
char g_active_path[PATH_MAX];
char g_action_path[PATH_MAX];
char g_log_path[PATH_MAX];
uint64_t g_action_seq = 0;
volatile time_t g_last_host_frame = 0;
int g_stream_count = 0;
int g_verbose = 0;
int g_use_system_proxy = 1;
volatile int g_proxy_applied = 0;
pthread_mutex_t g_proxy_lock = PTHREAD_MUTEX_INITIALIZER;
static int g_signal_pipe[2] = {-1, -1};


void logmsg(const char *fmt, ...) {
    char line[1024];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(line, sizeof(line), fmt, ap);
    va_end(ap);

    pthread_mutex_lock(&g_log_lock);
    if (g_log_path[0]) {
        int fd = open(g_log_path, O_WRONLY | O_CREAT | O_APPEND, 0644);
        if (fd >= 0) {
            struct stat st;
            if (fstat(fd, &st) == 0 && st.st_size > (256 * 1024)) {
                ftruncate(fd, 0);
            }
            char tmp[1200]; int n = snprintf(tmp, sizeof(tmp), "%ld %s\n", (long)time(NULL), line); if (n > 0) { ssize_t w = write(fd, tmp, (size_t)n); (void)w; }
            close(fd);
        }
    }
    if (g_verbose || !g_log_path[0]) {
        fprintf(stderr, "tetherbackd: %s\n", line);
    }
    pthread_mutex_unlock(&g_log_lock);
}

const char *ci_strstr(const char *hay, const char *needle) {
    size_t n = strlen(needle);
    for (; *hay; hay++) {
        if (strncasecmp(hay, needle, n) == 0) return hay;
    }
    return NULL;
}

static int env_int(const char *name, int def) {
    const char *v = getenv(name);
    if (!v || !*v) return def;
    char *end = NULL;
    long n = strtol(v, &end, 0);
    if (end == v || n <= 0 || n > 65535) return def;
    return (int)n;
}

int write_full(int fd, const void *buf, size_t len) {
    const uint8_t *p = (const uint8_t *)buf;
    while (len > 0) {
        ssize_t n = send(fd, p, len, MSG_NOSIGNAL);
        if (n < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        if (n == 0) {
            errno = EPIPE;
            return -1;
        }
        p += n;
        len -= (size_t)n;
    }
    return 0;
}

int read_full(int fd, void *buf, size_t len) {
    uint8_t *p = (uint8_t *)buf;
    while (len > 0) {
        ssize_t n = recv(fd, p, len, 0);
        if (n < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        if (n == 0) {
            errno = ECONNRESET;
            return -1;
        }
        p += n;
        len -= (size_t)n;
    }
    return 0;
}

int send_frame(int fd, uint8_t type, uint32_t stream, const void *data, uint32_t len) {
    if (len > MAX_PAYLOAD) return -1;
    uint8_t hdr[12];
    hdr[0] = type;
    hdr[1] = 0;
    hdr[2] = hdr[3] = 0;
    hdr[4] = (uint8_t)(stream >> 24);
    hdr[5] = (uint8_t)(stream >> 16);
    hdr[6] = (uint8_t)(stream >> 8);
    hdr[7] = (uint8_t)(stream);
    hdr[8] = (uint8_t)(len >> 24);
    hdr[9] = (uint8_t)(len >> 16);
    hdr[10] = (uint8_t)(len >> 8);
    hdr[11] = (uint8_t)(len);

    pthread_mutex_lock(&g_usb_lock);
    if (g_usb_fd < 0 || g_usb_fd != fd) {
        pthread_mutex_unlock(&g_usb_lock);
        return -1;
    }
    int rc = write_full(fd, hdr, sizeof(hdr));
    if (rc == 0 && len > 0) rc = write_full(fd, data, len);
    pthread_mutex_unlock(&g_usb_lock);
    return rc;
}

static int read_frame(int fd, uint8_t *type, uint32_t *stream, uint8_t **payload, uint32_t *len) {
    uint8_t hdr[12];
    if (read_full(fd, hdr, sizeof(hdr)) != 0) return -1;
    *type = hdr[0];
    *stream = ((uint32_t)hdr[4] << 24) | ((uint32_t)hdr[5] << 16) |
              ((uint32_t)hdr[6] << 8) | (uint32_t)hdr[7];
    *len = ((uint32_t)hdr[8] << 24) | ((uint32_t)hdr[9] << 16) |
           ((uint32_t)hdr[10] << 8) | (uint32_t)hdr[11];
    *payload = NULL;
    if (*len > MAX_PAYLOAD) return -1;
    if (*len > 0) {
        *payload = (uint8_t *)malloc(*len);
        if (!*payload) return -1;
        if (read_full(fd, *payload, *len) != 0) {
            free(*payload);
            *payload = NULL;
            return -1;
        }
    }
    return 0;
}

void set_timeouts(int fd, int recv_sec, int send_sec) {
    struct timeval tv;
    if (recv_sec >= 0) {
        tv.tv_sec = recv_sec;
        tv.tv_usec = 0;
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    }
    if (send_sec >= 0) {
        tv.tv_sec = send_sec;
        tv.tv_usec = 0;
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
    }
    int one = 1;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));
    setsockopt(fd, SOL_SOCKET, SO_KEEPALIVE, &one, sizeof(one));
}

/* ------------------------------------------------------------------ */
/* Stream table                                                        */
/* ------------------------------------------------------------------ */

struct stream *stream_new(uint32_t id, int fd, uint8_t mode, const char *target, int host_open) {
    pthread_mutex_lock(&g_streams_lock);
    if (g_stream_count >= 256) {
        pthread_mutex_unlock(&g_streams_lock);
        logmsg("stream limit reached; rejecting connection");
        return NULL;
    }
    g_stream_count++;
    pthread_mutex_unlock(&g_streams_lock);
    struct stream *st = (struct stream *)calloc(1, sizeof(*st));
    if (!st) {
        pthread_mutex_lock(&g_streams_lock);
        g_stream_count--;
        pthread_mutex_unlock(&g_streams_lock);
        return NULL;
    }
    st->id = id;
    st->fd = fd;
    st->mode = mode;
    st->host_open = host_open;
    st->refs = 1;
    st->target = target ? strdup(target) : NULL;
    pthread_mutex_init(&st->lock, NULL);
    pthread_cond_init(&st->cond, NULL);
    pthread_mutex_lock(&g_streams_lock);
    st->next = g_streams;
    g_streams = st;
    pthread_mutex_unlock(&g_streams_lock);
    return st;
}

struct stream *stream_lookup_ref(uint32_t id) {
    struct stream *st;
    pthread_mutex_lock(&g_streams_lock);
    for (st = g_streams; st; st = st->next) {
        if (st->id == id) {
            pthread_mutex_lock(&st->lock);
            if (st->closed) {
                pthread_mutex_unlock(&st->lock);
                st = NULL;
            } else {
                st->refs++;
            }
            pthread_mutex_unlock(&st->lock);
            break;
        }
    }
    pthread_mutex_unlock(&g_streams_lock);
    return st;
}

static void stream_remove_locked(struct stream *st) {
    struct stream **pp = &g_streams;
    while (*pp) {
        if (*pp == st) {
            *pp = st->next;
            return;
        }
        pp = &(*pp)->next;
    }
}

void stream_close_fd(struct stream *st) {
    int fd = -1;
    FILE *fp = NULL;
    pthread_mutex_lock(&st->lock);
    if (!st->closed) {
        st->closed = 1;
        fd = st->fd;
        st->fd = -1;
        pthread_cond_broadcast(&st->cond);
    }
    fp = st->deb_fp;
    st->deb_fp = NULL;
    pthread_mutex_unlock(&st->lock);
    if (fd >= 0) {
        shutdown(fd, SHUT_RDWR);
        close(fd);
    }
    if (fp) fclose(fp);
}

void stream_unref(struct stream *st) {
    int free_it = 0;
    pthread_mutex_lock(&g_streams_lock);
    pthread_mutex_lock(&st->lock);
    st->refs--;
    if (st->refs <= 0) {
        free_it = 1;
        stream_remove_locked(st);
    }
    pthread_mutex_unlock(&st->lock);
    if (free_it && g_stream_count > 0) g_stream_count--;
    pthread_mutex_unlock(&g_streams_lock);
    if (!free_it) return;
    if (st->deb_path) {
        unlink(st->deb_path);
        free(st->deb_path);
    }
    free(st->target);
    pthread_mutex_destroy(&st->lock);
    pthread_cond_destroy(&st->cond);
    free(st);
}

static void stream_release_base(struct stream *st) {
    int release = 0;
    pthread_mutex_lock(&st->lock);
    if (st->host_open && !st->base_released) {
        st->base_released = 1;
        release = 1;
    }
    pthread_mutex_unlock(&st->lock);
    if (release) stream_unref(st);
}

static void stream_signal_open(struct stream *st, int ok) {
    pthread_mutex_lock(&st->lock);
    st->open_ok = ok;
    pthread_cond_broadcast(&st->cond);
    pthread_mutex_unlock(&st->lock);
}

int stream_wait_open(struct stream *st, int seconds) {
    struct timespec ts;
    struct timeval now;
    gettimeofday(&now, NULL);
    ts.tv_sec = now.tv_sec + seconds;
    ts.tv_nsec = now.tv_usec * 1000;
    int ok = 0;
    pthread_mutex_lock(&st->lock);
    while (!st->open_ok && !st->closed) {
        if (pthread_cond_timedwait(&st->cond, &st->lock, &ts) == ETIMEDOUT) break;
    }
    ok = st->open_ok;
    pthread_mutex_unlock(&st->lock);
    return ok;
}

void close_all_streams(void) {
    struct stream *list = NULL;
    pthread_mutex_lock(&g_streams_lock);
    for (struct stream *st = g_streams; st; st = st->next) {
        pthread_mutex_lock(&st->lock);
        if (!st->closed) {
            st->closed = 1;
            pthread_cond_broadcast(&st->cond);
            if (st->fd >= 0) {
                shutdown(st->fd, SHUT_RDWR);
                close(st->fd);
                st->fd = -1;
            }
        }
        pthread_mutex_unlock(&st->lock);
    }
    (void)list;
    pthread_mutex_unlock(&g_streams_lock);
}

/* ------------------------------------------------------------------ */
/* State files / companion actions                                     */
/* ------------------------------------------------------------------ */

static void enable_system_proxy(void) {
    if (!g_use_system_proxy || !g_running) return;
    pthread_mutex_lock(&g_proxy_lock);
    if (tb_system_proxy_enable(g_http_port, g_state_dir) != 0) {
        logmsg("warning: could not write configd proxy state");
    } else {
        g_proxy_applied = 1;
        logmsg("configd proxy state enabled (127.0.0.1:%d)", g_http_port);
    }
    pthread_mutex_unlock(&g_proxy_lock);
}

void restore_system_proxy(void) {
    if (!g_use_system_proxy) return;
    pthread_mutex_lock(&g_proxy_lock);
    if (g_proxy_applied) {
        tb_system_proxy_restore(g_state_dir);
        g_proxy_applied = 0;
    }
    pthread_mutex_unlock(&g_proxy_lock);
}

static int usb_socket_alive(void) {
    int fd = -1;
    pthread_mutex_lock(&g_usb_lock);
    fd = g_usb_fd;
    pthread_mutex_unlock(&g_usb_lock);
    if (fd < 0) return 0;
    char c;
    ssize_t n = recv(fd, &c, 1, MSG_PEEK | MSG_DONTWAIT);
    if (n == 0) return 0;
    if (n < 0) {
        if (errno == EAGAIN || errno == EWOULDBLOCK) return 1;
        return 0;
    }
    return 1;
}

static void *proxy_watchdog_thread(void *arg) {
    (void)arg;
    int absent_ticks = 0;
    while (g_running) {
        sleep(1);
        if (!g_use_system_proxy) continue;
        if (usb_socket_alive()) { absent_ticks = 0; continue; }
        absent_ticks++;
        if (g_proxy_applied && absent_ticks >= 2) {
            logmsg("watchdog: host absent, restoring configd state");
            pthread_mutex_lock(&g_usb_lock);
            g_usb_fd = -1;
            pthread_mutex_unlock(&g_usb_lock);
            clear_active();
            restore_system_proxy();
        }
    }
    return NULL;
}

#define TB_NOTIFY_ACTIVE "com.n4vxn.tetherback.active"

static int g_active_notify_token = -1;
static int g_active_notify_state = -1;
static pthread_mutex_t g_active_notify_lock = PTHREAD_MUTEX_INITIALIZER;

void tb_notify_init(void) {
    if (notify_register_check(TB_NOTIFY_ACTIVE, &g_active_notify_token) != 0) {
        g_active_notify_token = -1;
    }
}

static void tb_notify_state(int active) {
    if (g_active_notify_token < 0) return;
    pthread_mutex_lock(&g_active_notify_lock);
    if (g_active_notify_state != active &&
        notify_set_state(g_active_notify_token, active ? 1 : 0) == NOTIFY_STATUS_OK) {
        g_active_notify_state = active;
        notify_post(TB_NOTIFY_ACTIVE);
    }
    pthread_mutex_unlock(&g_active_notify_lock);
}

void touch_active(void) {
    tb_notify_state(1);
    if (!g_active_path[0]) return;
    int fd = open(g_active_path, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd >= 0) {
        char tmp[128]; int n = snprintf(tmp, sizeof(tmp), "%ld %d\n", (long)time(NULL), (int)getpid()); if (n > 0) { ssize_t w = write(fd, tmp, (size_t)n); (void)w; }
        close(fd);
    }
}

void clear_active(void) {
    tb_notify_state(0);
    if (g_active_path[0]) unlink(g_active_path);
}

static int base64_decode(const char *in, uint8_t **out, size_t *outlen) {
    static const char tbl[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    size_t n = strlen(in);
    uint8_t *buf = (uint8_t *)malloc((n / 4 + 1) * 3 + 8);
    if (!buf) return -1;
    size_t o = 0;
    int val = 0, bits = 0;
    for (size_t i = 0; i < n; i++) {
        char c = in[i];
        if (c == '=') break;
        const char *p = strchr(tbl, c);
        if (!p) continue;
        val = (val << 6) | (int)(p - tbl);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            buf[o++] = (uint8_t)((val >> bits) & 0xff);
        }
    }
    buf[o] = 0;
    *out = buf;
    *outlen = o;
    return 0;
}

static void action_write(const char *kind, const char *value) {
    if (!g_action_path[0]) return;
    g_action_seq++;
    char tmp[PATH_MAX];
    snprintf(tmp, sizeof(tmp), "%s.tmp", g_action_path);
    int fd = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd < 0) return;
    char body[4096];
    int n = snprintf(body, sizeof(body), "SEQ %llu\n%s\n%s", (unsigned long long)g_action_seq, kind, value);
    if (n > 0) { ssize_t w = write(fd, body, (size_t)n); (void)w; }
    fsync(fd);
    close(fd);
    rename(tmp, g_action_path);
}

struct ca_job {
    uint8_t *pem;
    size_t len;
};

static void *ca_job_thread(void *arg) {
    struct ca_job *j = (struct ca_job *)arg;
    int rc = tb_install_ca((const char *)j->pem, j->len);
    logmsg("CA install %s (%zu bytes)", rc == 0 ? "ok" : "failed", j->len);
    free(j->pem);
    free(j);
    return NULL;
}

static void handle_control(const uint8_t *payload, uint32_t len) {
    if (!payload || len == 0) return;
    char *msg = (char *)malloc(len + 1);
    if (!msg) return;
    memcpy(msg, payload, len);
    msg[len] = 0;
    char *tab = strchr(msg, '\t');
    if (!tab) {
        logmsg("control: %s", msg);
        free(msg);
        return;
    }
    *tab = 0;
    const char *cmd = msg;
    const char *arg = tab + 1;
    if (strcmp(cmd, "clipboard") == 0) {
        uint8_t *decoded = NULL;
        size_t dlen = 0;
        if (base64_decode(arg, &decoded, &dlen) == 0) {
            action_write("CLIPBOARD", (char *)decoded);
            logmsg("clipboard action queued");
            free(decoded);
        }
    } else if (strcmp(cmd, "status") == 0) {
        char status[256];
        snprintf(status, sizeof(status), "status\ttetherbackd %s pid=%d usb=%d http=%d socks=%d configd=%d",
                 TB_VERSION, (int)getpid(), g_usb_fd >= 0, g_http_port, g_socks_port, g_proxy_applied);
        send_frame(g_usb_fd, T_CONTROL, 0, status, (uint32_t)strlen(status));
    } else if (strcmp(cmd, "ping") == 0) {
        send_frame(g_usb_fd, T_CONTROL, 0, "pong\t", 5);
    } else if (strcmp(cmd, "install-ca") == 0) {
        uint8_t *pem = NULL;
        size_t plen = 0;
        if (base64_decode(arg, &pem, &plen) == 0) {
            struct ca_job *job = (struct ca_job *)malloc(sizeof(*job));
            if (job) {
                job->pem = pem;
                job->len = plen;
                pthread_t t;
                if (pthread_create(&t, NULL, ca_job_thread, job) == 0) {
                    pthread_detach(t);
                } else {
                    free(pem);
                    free(job);
                    logmsg("CA install: no thread");
                }
            } else {
                free(pem);
                logmsg("CA install: no memory");
            }
        } else {
            logmsg("CA install: bad base64");
        }
    } else {
        logmsg("unknown control command: %s", cmd);
    }
    free(msg);
}

/* ------------------------------------------------------------------ */
/* .deb install / file push                                            */
/* ------------------------------------------------------------------ */

static int mkdir_parents(const char *path) {
    char tmp[PATH_MAX];
    snprintf(tmp, sizeof(tmp), "%s", path);
    char *p = strrchr(tmp, '/');
    if (!p) return 0;
    *p = 0;
    for (char *q = tmp + 1; *q; q++) {
        if (*q == '/') {
            *q = 0;
            mkdir(tmp, 0755);
            *q = '/';
        }
    }
    return mkdir(tmp, 0755);
}

static void run_deb_install(struct stream *st) {
    if (!st->deb_path) {
        send_frame(g_usb_fd, T_OPEN_ERR, st->id, "deb: no file", 11);
        return;
    }
    const char *dpkg = getenv("TETHERBACK_DPKG");
    if (!dpkg || !*dpkg) dpkg = "/usr/bin/dpkg";
    if (access(dpkg, X_OK) != 0) dpkg = "/usr/bin/dpkg";

    int pipefd[2];
    if (pipe(pipefd) != 0) return;
    pid_t pid = fork();
    if (pid == 0) {
        dup2(pipefd[1], STDOUT_FILENO);
        dup2(pipefd[1], STDERR_FILENO);
        close(pipefd[0]);
        close(pipefd[1]);
        setenv("DEBIAN_FRONTEND", "noninteractive", 1);
        execl(dpkg, "dpkg", "-i", st->deb_path, (char *)NULL);
        _exit(127);
    }
    close(pipefd[1]);
    if (pid < 0) {
        close(pipefd[0]);
        return;
    }
    char buf[4096];
    ssize_t n;
    while ((n = read(pipefd[0], buf, sizeof(buf))) > 0) {
        send_frame(g_usb_fd, T_DATA, st->id, buf, (uint32_t)n);
    }
    close(pipefd[0]);
    int status = 0;
    waitpid(pid, &status, 0);
    char done[128];
    snprintf(done, sizeof(done), "\n[tetherbackd] dpkg exit=%d\n", WIFEXITED(status) ? WEXITSTATUS(status) : -1);
    send_frame(g_usb_fd, T_DATA, st->id, done, (uint32_t)strlen(done));
    unlink(st->deb_path);
    free(st->deb_path);
    st->deb_path = NULL;
}

static int open_deb_target(struct stream *st) {
    if (st->mode == M_FILE) {
        if (!st->target || !*st->target) return -1;
        if (strstr(st->target, "..")) return -1;
        mkdir_parents(st->target);
        int fd = open(st->target, O_WRONLY | O_CREAT | O_TRUNC, 0644);
        return fd;
    }
    char path[PATH_MAX];
    snprintf(path, sizeof(path), "/tmp/tetherback-%d-%u.deb", (int)getpid(), st->id);
    st->deb_path = strdup(path);
    int fd = open(path, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    return fd;
}

static int stream_write_data(struct stream *st, const uint8_t *data, uint32_t len) {
    pthread_mutex_lock(&st->lock);
    if (st->mode == M_DEB || st->mode == M_FILE) {
        if (!st->deb_fp && !st->closed) {
            int fd = open_deb_target(st);
            if (fd >= 0) st->deb_fp = fdopen(fd, "wb");
        }
        FILE *fp = st->deb_fp;
        if (!fp) {
            pthread_mutex_unlock(&st->lock);
            return -1;
        }
        // Keep the lock across fwrite so stream_close_fd cannot fclose the
        // FILE while it is still being written.
        int rc = fwrite(data, 1, len, fp) == len ? 0 : -1;
        pthread_mutex_unlock(&st->lock);
        return rc;
    }
    if (st->closed || st->fd < 0) {
        pthread_mutex_unlock(&st->lock);
        return -1;
    }
    int rc = write_full(st->fd, data, len);
    pthread_mutex_unlock(&st->lock);
    return rc == 0 ? 0 : -1;
}

/* ------------------------------------------------------------------ */
/* USB session                                                         */
/* ------------------------------------------------------------------ */

static void handle_open_from_host(const uint8_t *payload, uint32_t len) {
    if (len < 1) return;
    uint8_t mode = payload[0];
    char target[PATH_MAX];
    uint32_t n = len - 1;
    if (n >= sizeof(target)) n = sizeof(target) - 1;
    memcpy(target, payload + 1, n);
    target[n] = 0;

    if (mode != M_DEB && mode != M_FILE) {
        /* The host should not open proxy streams. */
        return;
    }
    uint32_t id;
    pthread_mutex_lock(&g_streams_lock);
    id = g_next_stream;
    g_next_stream += 2;
    pthread_mutex_unlock(&g_streams_lock);

    struct stream *st = stream_new(id, -1, mode, target, 1);
    if (!st) return;
    stream_signal_open(st, 1);
    if (send_frame(g_usb_fd, T_OPEN_OK, id, NULL, 0) != 0) {
        stream_close_fd(st);
        stream_release_base(st);
    }
}

static void handle_usb_frame(uint8_t type, uint32_t id, uint8_t *payload, uint32_t len) {
    struct stream *st;
    switch (type) {
    case T_PING:
        send_frame(g_usb_fd, T_PONG, 0, NULL, 0);
        break;
    case T_OPEN:
        handle_open_from_host(payload, len);
        break;
    case T_OPEN_OK:
        st = stream_lookup_ref(id);
        if (st) {
            stream_signal_open(st, 1);
            stream_unref(st);
        }
        break;
    case T_OPEN_ERR:
        st = stream_lookup_ref(id);
        if (st) {
            stream_signal_open(st, 0);
            stream_close_fd(st);
            stream_unref(st);
        }
        break;
    case T_DATA:
        st = stream_lookup_ref(id);
        if (st) {
            if (stream_write_data(st, payload, len) != 0) {
                send_frame(g_usb_fd, T_CLOSE, id, NULL, 0);
                stream_close_fd(st);
            }
            stream_unref(st);
        }
        break;
    case T_FIN:
        st = stream_lookup_ref(id);
        if (st) {
            if (st->mode == M_DEB || st->mode == M_FILE) {
                pthread_mutex_lock(&st->lock);
                if (st->deb_fp) {
                    fclose(st->deb_fp);
                    st->deb_fp = NULL;
                }
                pthread_mutex_unlock(&st->lock);
                if (st->mode == M_DEB) {
                    run_deb_install(st);
                    send_frame(g_usb_fd, T_CLOSE, id, NULL, 0);
                    stream_close_fd(st);
                } else {
                    send_frame(g_usb_fd, T_DATA, id, "[tetherbackd] file pushed\n", 25);
                    send_frame(g_usb_fd, T_CLOSE, id, NULL, 0);
                    stream_close_fd(st);
                }
            } else if (st->fd >= 0) {
                shutdown(st->fd, SHUT_WR);
            }
            stream_release_base(st);
            stream_unref(st);
        }
        break;
    case T_CLOSE:
        st = stream_lookup_ref(id);
        if (st) {
            stream_close_fd(st);
            stream_release_base(st);
            stream_unref(st);
        }
        break;
    case T_CONTROL:
        handle_control(payload, len);
        break;
    default:
        break;
    }
}

void *usb_session_thread(void *arg) {
    int fd = (int)(intptr_t)arg;
    unsigned long epoch;

    set_timeouts(fd, 3, 10);

    /* The first frame must be a valid HELLO. Only then do we advertise an
     * active tunnel to the tweak. */
    uint8_t type = 0;
    uint32_t id = 0, len = 0;
    uint8_t *payload = NULL;
    int hello_ok = 0;
    if (read_frame(fd, &type, &id, &payload, &len) == 0) {
        if (type == T_HELLO && len >= 6 && memcmp(payload, kMagic, 4) == 0) {
            uint8_t ack[8];
            memcpy(ack, kMagic, 4);
            ack[4] = 1;
            ack[5] = 0;
            ack[6] = 0;
            ack[7] = 0;
            pthread_mutex_lock(&g_usb_lock);
            g_usb_fd = fd;
            epoch = ++g_usb_epoch;
            pthread_mutex_unlock(&g_usb_lock);
            if (send_frame(fd, T_HELLO_ACK, 0, ack, sizeof(ack)) == 0) {
                hello_ok = 1;
            }
        }
        free(payload);
        payload = NULL;
    }

    if (hello_ok) {
        touch_active();
        enable_system_proxy();
        logmsg("host connected");
    } else {
        pthread_mutex_lock(&g_usb_lock);
        if (g_usb_fd == fd) g_usb_fd = -1;
        pthread_mutex_unlock(&g_usb_lock);
        close(fd);
        return NULL;
    }

    time_t last_proxy_refresh = 0;
    for (;;) {
        type = 0;
        id = 0;
        len = 0;
        payload = NULL;
        if (read_frame(fd, &type, &id, &payload, &len) != 0) {
            if (errno == EAGAIN || errno == EWOULDBLOCK) {
                if (!g_running) break;
                time_t now = time(NULL);
                if (g_last_host_frame && now - g_last_host_frame > 10) {
                    logmsg("host heartbeat timeout");
                    break;
                }
                touch_active();
                if (g_use_system_proxy && now - last_proxy_refresh >= 4) {
                    tb_system_proxy_enable(g_http_port, g_state_dir);
                    last_proxy_refresh = now;
                }
                continue;
            }
            break;
        }
        g_last_host_frame = time(NULL);
        handle_usb_frame(type, id, payload, len);
        free(payload);
    }

    int current = 0;
    pthread_mutex_lock(&g_usb_lock);
    if (g_usb_epoch == epoch && g_usb_fd == fd) {
        g_usb_fd = -1;
        clear_active();
        current = 1;
    }
    pthread_mutex_unlock(&g_usb_lock);
    if (current) {
        close_all_streams();
        restore_system_proxy();
    }
    close(fd);
    logmsg("host disconnected");
    return NULL;
}


/* ------------------------------------------------------------------ */
/* Tiny local DNS responder                                            */
/*                                                                     */
/* SCNetworkReachabilityCreateWithName and some legacy clients still   */
/* resolve names locally. With Wi-Fi off, answer A queries with         */
/* 127.0.0.1 so those checks complete instantly; HTTP/HTTPS traffic     */
/* still goes through the 127.0.0.1 proxy and is resolved on the host.  */
/* ------------------------------------------------------------------ */

static void on_signal(int sig) {
    (void)sig;
    g_running = 0;
    /* Signal context: only async-signal-safe operations. Configd/notify work
     * and the safe restore happen in main after the self-pipe wakes it. */
    if (g_active_path[0]) unlink(g_active_path);
    if (g_signal_pipe[1] >= 0) {
        char c = 1;
        ssize_t w = write(g_signal_pipe[1], &c, 1);
        (void)w;
    }
}

int main(int argc, char **argv) {
    for (int i = 1; i < argc; i++) {
        if (strcmp(argv[i], "--verbose") == 0 || strcmp(argv[i], "-v") == 0) g_verbose = 1;
    }
    struct rlimit rl;
    rl.rlim_cur = 4096;
    rl.rlim_max = 4096;
    if (setrlimit(RLIMIT_NOFILE, &rl) != 0) {
        rl.rlim_cur = 1024;
        rl.rlim_max = 1024;
        setrlimit(RLIMIT_NOFILE, &rl);
    }
    if (pipe(g_signal_pipe) == 0) {
        int flags = fcntl(g_signal_pipe[0], F_GETFL, 0);
        fcntl(g_signal_pipe[0], F_SETFL, flags | O_NONBLOCK);
        flags = fcntl(g_signal_pipe[1], F_GETFL, 0);
        fcntl(g_signal_pipe[1], F_SETFL, flags | O_NONBLOCK);
    }
    signal(SIGPIPE, SIG_IGN);
    signal(SIGTERM, on_signal);
    signal(SIGINT, on_signal);

    const char *state = getenv("TETHERBACK_STATE_DIR");
    if (!state || !*state) state = "/var/mobile/Media/TetherBack";
    snprintf(g_state_dir, sizeof(g_state_dir), "%s", state);
    if (mkdir(g_state_dir, 0755) != 0 && errno != EEXIST) {
        snprintf(g_state_dir, sizeof(g_state_dir), "/tmp/tetherback");
        mkdir(g_state_dir, 0755);
    }
    snprintf(g_active_path, sizeof(g_active_path), "%s/active", g_state_dir);
    snprintf(g_action_path, sizeof(g_action_path), "%s/action", g_state_dir);
    snprintf(g_log_path, sizeof(g_log_path), "%s/tetherbackd.log", g_state_dir);
    tb_notify_init();
    clear_active();

    if (argc > 1 && strcmp(argv[1], "--restore") == 0) {
        tb_system_proxy_restore(g_state_dir);
        return 0;
    }

    g_usb_port = env_int("TETHERBACK_USB_PORT", DEFAULT_USB_PORT);
    g_http_port = env_int("TETHERBACK_HTTP_PORT", DEFAULT_HTTP_PORT);
    g_socks_port = env_int("TETHERBACK_SOCKS_PORT", DEFAULT_SOCKS_PORT);
    int dns_port = env_int("TETHERBACK_DNS_PORT", 53);
    g_action_seq = (uint64_t)time(NULL) * 1000;
    if (getenv("TETHERBACK_NO_SYSTEM_PROXY") && strcmp(getenv("TETHERBACK_NO_SYSTEM_PROXY"), "0") != 0) {
        g_use_system_proxy = 0;
    }

    if (g_use_system_proxy) tb_system_proxy_restore(g_state_dir);
    umask(0);
    logmsg("tetherbackd %s starting (usb=%d http=%d socks=%d state=%s)",
           TB_VERSION, g_usb_port, g_http_port, g_socks_port, g_state_dir);

    int usb_lfd = listen_local(g_usb_port);
    int http_lfd = listen_local(g_http_port);
    int socks_lfd = listen_local(g_socks_port);
    int dns_fd = listen_dns(dns_port);
    if (usb_lfd < 0) {
        logmsg("cannot listen on USB port %d: %s", g_usb_port, strerror(errno));
        return 2;
    }
    if (http_lfd < 0) logmsg("cannot listen on HTTP port %d: %s", g_http_port, strerror(errno));
    if (socks_lfd < 0) logmsg("cannot listen on SOCKS port %d: %s", g_socks_port, strerror(errno));
    if (dns_fd < 0) logmsg("cannot listen on DNS port %d: %s", dns_port, strerror(errno));

    pthread_t t;
    pthread_create(&t, NULL, usb_listen_thread, (void *)(intptr_t)usb_lfd);
    pthread_detach(t);
    if (http_lfd >= 0) {
        struct listen_arg *la = (struct listen_arg *)malloc(sizeof(*la));
        if (la) {
            la->fd = http_lfd;
            la->mode = M_HTTP;
            pthread_create(&t, NULL, listen_thread, la);
            pthread_detach(t);
        }
    }
    if (socks_lfd >= 0) {
        struct listen_arg *la = (struct listen_arg *)malloc(sizeof(*la));
        if (la) {
            la->fd = socks_lfd;
            la->mode = M_SOCKS;
            pthread_create(&t, NULL, listen_thread, la);
            pthread_detach(t);
        }
    }
    if (dns_fd >= 0) {
        pthread_create(&t, NULL, dns_thread, (void *)(intptr_t)dns_fd);
        pthread_detach(t);
    }
    pthread_create(&t, NULL, proxy_watchdog_thread, NULL);
    pthread_detach(t);

    while (g_running) {
        if (g_signal_pipe[0] < 0) {
            pause();
            break;
        }
        struct pollfd pfd;
        pfd.fd = g_signal_pipe[0];
        pfd.events = POLLIN;
        pfd.revents = 0;
        int pr = poll(&pfd, 1, 1000);
        if (pr > 0 && (pfd.revents & POLLIN)) break;
    }
    clear_active();
    if (g_running == 0) restore_system_proxy();
    return 0;
}
