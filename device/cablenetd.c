/*
 * cablenetd - CableNet device daemon for iPhone OS 3.x
 *
 * Listens on 127.0.0.1 for the host's usbmuxd connection, multiplexes local
 * HTTP/SOCKS proxy connections over the USB cable, and provides small
 * companion helpers (open URL, clipboard, .deb install).
 *
 * This file is portable POSIX C. It is built for armv6/armv7 with the 3.1.3
 * SDK, and can also be compiled for macOS/Linux for local integration tests.
 */

#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <strings.h>
#include <time.h>
#include <unistd.h>

#include "CableNetSystemProxy.h"

#ifndef PATH_MAX
#define PATH_MAX 4096
#endif

#define CN_VERSION "1.0"
#define DEFAULT_USB_PORT 62080
#define DEFAULT_HTTP_PORT 8080
#define DEFAULT_SOCKS_PORT 1080

#define MAX_PAYLOAD (4u << 20)
#define MAX_DATA (32u << 10)
#define IO_BUF (16u << 10)
#define DEB_MAX (256u << 20)

#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif

enum {
    T_HELLO = 0x01,
    T_HELLO_ACK = 0x02,
    T_OPEN = 0x10,
    T_OPEN_OK = 0x11,
    T_OPEN_ERR = 0x12,
    T_DATA = 0x20,
    T_FIN = 0x21,
    T_CLOSE = 0x22,
    T_PING = 0x30,
    T_PONG = 0x31,
    T_CONTROL = 0x40,
};

enum {
    M_HTTP = 0x01,
    M_SOCKS = 0x02,
    M_DEB = 0x03,
    M_FILE = 0x04,
};

static const uint8_t kMagic[4] = {'C', 'B', 'N', '1'};

struct stream {
    uint32_t id;
    int fd;              /* local client socket, or -1 for host jobs */
    int host_open;       /* opened by host (deb/file) */
    uint8_t mode;
    int refs;
    int open_ok;
    int closed;
    int base_released;
    char *target;
    char *deb_path;
    FILE *deb_fp;
    pthread_mutex_t lock;
    pthread_cond_t cond;
    struct stream *next;
};

static int g_usb_port = DEFAULT_USB_PORT;
static int g_http_port = DEFAULT_HTTP_PORT;
static int g_socks_port = DEFAULT_SOCKS_PORT;
static int g_usb_fd = -1;
static unsigned long g_usb_epoch = 0;
static pthread_mutex_t g_usb_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_mutex_t g_streams_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_mutex_t g_log_lock = PTHREAD_MUTEX_INITIALIZER;
static struct stream *g_streams = NULL;
static uint32_t g_next_stream = 1;
static volatile sig_atomic_t g_running = 1;
static char g_state_dir[PATH_MAX];
static char g_active_path[PATH_MAX];
static char g_action_path[PATH_MAX];
static char g_log_path[PATH_MAX];
static uint64_t g_action_seq = 0;
static volatile time_t g_last_host_frame = 0;
static int g_stream_count = 0;
static int g_verbose = 0;
static int g_use_system_proxy = 1;
static volatile int g_proxy_applied = 0;
static void clear_active(void);

static void logmsg(const char *fmt, ...) {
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
        fprintf(stderr, "cablenetd: %s\n", line);
    }
    pthread_mutex_unlock(&g_log_lock);
}

static const char *ci_strstr(const char *hay, const char *needle) {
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

static int write_full(int fd, const void *buf, size_t len) {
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

static int read_full(int fd, void *buf, size_t len) {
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

static int send_frame(int fd, uint8_t type, uint32_t stream, const void *data, uint32_t len) {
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

static void set_timeouts(int fd, int recv_sec, int send_sec) {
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

static struct stream *stream_new(uint32_t id, int fd, uint8_t mode, const char *target, int host_open) {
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

static struct stream *stream_lookup_ref(uint32_t id) {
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

static void stream_close_fd(struct stream *st) {
    int fd = -1;
    pthread_mutex_lock(&st->lock);
    if (!st->closed) {
        st->closed = 1;
        fd = st->fd;
        st->fd = -1;
        pthread_cond_broadcast(&st->cond);
    }
    pthread_mutex_unlock(&st->lock);
    if (fd >= 0) {
        shutdown(fd, SHUT_RDWR);
        close(fd);
    }
    if (st->deb_fp) {
        fclose(st->deb_fp);
        st->deb_fp = NULL;
    }
}

static void stream_unref(struct stream *st) {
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

static int stream_wait_open(struct stream *st, int seconds) {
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

static void close_all_streams(void) {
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
    if (!g_use_system_proxy) return;
    if (cn_system_proxy_enable(g_http_port, g_state_dir) != 0) {
        logmsg("warning: could not write configd proxy state");
    } else {
        g_proxy_applied = 1;
        logmsg("configd proxy state enabled (127.0.0.1:%d)", g_http_port);
    }
}

static void restore_system_proxy(void) {
    if (!g_use_system_proxy) return;
    if (g_proxy_applied) {
        cn_system_proxy_restore(g_state_dir);
        g_proxy_applied = 0;
    }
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

static void touch_active(void) {
    if (!g_active_path[0]) return;
    int fd = open(g_active_path, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd >= 0) {
        char tmp[128]; int n = snprintf(tmp, sizeof(tmp), "%ld %d\n", (long)time(NULL), (int)getpid()); if (n > 0) { ssize_t w = write(fd, tmp, (size_t)n); (void)w; }
        close(fd);
    }
}

static void clear_active(void) {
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
    if (strcmp(cmd, "openurl") == 0 || strcmp(cmd, "clipboard") == 0) {
        uint8_t *decoded = NULL;
        size_t dlen = 0;
        if (base64_decode(arg, &decoded, &dlen) == 0) {
            action_write(strcmp(cmd, "openurl") == 0 ? "OPENURL" : "CLIPBOARD", (char *)decoded);
            free(decoded);
            logmsg("action %s queued", cmd);
        }
    } else if (strcmp(cmd, "status") == 0) {
        char status[256];
        snprintf(status, sizeof(status), "status\tcablenetd %s pid=%d usb=%d http=%d socks=%d configd=%d",
                 CN_VERSION, (int)getpid(), g_usb_fd >= 0, g_http_port, g_socks_port, g_proxy_applied);
        send_frame(g_usb_fd, T_CONTROL, 0, status, (uint32_t)strlen(status));
    } else if (strcmp(cmd, "ping") == 0) {
        send_frame(g_usb_fd, T_CONTROL, 0, "pong\t", 5);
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
    const char *dpkg = getenv("CABLENET_DPKG");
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
    snprintf(done, sizeof(done), "\n[cablenetd] dpkg exit=%d\n", WIFEXITED(status) ? WEXITSTATUS(status) : -1);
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
    snprintf(path, sizeof(path), "/tmp/cablenet-%d-%u.deb", (int)getpid(), st->id);
    st->deb_path = strdup(path);
    int fd = open(path, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    return fd;
}

static int stream_write_data(struct stream *st, const uint8_t *data, uint32_t len) {
    if (st->mode == M_DEB || st->mode == M_FILE) {
        pthread_mutex_lock(&st->lock);
        if (!st->deb_fp && !st->closed) {
            int fd = open_deb_target(st);
            if (fd >= 0) st->deb_fp = fdopen(fd, "wb");
        }
        FILE *fp = st->deb_fp;
        pthread_mutex_unlock(&st->lock);
        if (!fp) return -1;
        return fwrite(data, 1, len, fp) == len ? 0 : -1;
    }
    if (st->fd < 0) return -1;
    if (write_full(st->fd, data, len) != 0) return -1;
    return 0;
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
                    send_frame(g_usb_fd, T_DATA, id, "[cablenetd] file pushed\n", 25);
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

static void *usb_session_thread(void *arg) {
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
                    cn_system_proxy_enable(g_http_port, g_state_dir);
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

static void dns_handle_packet(int fd) {
    uint8_t q[1500];
    struct sockaddr_in from;
    socklen_t flen = sizeof(from);
    ssize_t n = recvfrom(fd, q, sizeof(q), 0, (struct sockaddr *)&from, &flen);
    if (n < 12) return;
    size_t off = 12;
    while (off < (size_t)n) {
        uint8_t l = q[off];
        if (l == 0) { off++; break; }
        if ((l & 0xc0) != 0) return;
        off += (size_t)l + 1;
        if (off > (size_t)n) return;
    }
    if (off + 4 > (size_t)n) return;
    uint16_t qtype = (uint16_t)((q[off] << 8) | q[off + 1]);
    uint16_t qclass = (uint16_t)((q[off + 2] << 8) | q[off + 3]);
    size_t qlen = off + 4 - 12;

    uint8_t resp[1600];
    memset(resp, 0, sizeof(resp));
    memcpy(resp, q, 12);
    resp[2] = (uint8_t)(0x80 | (q[2] & 0x01));
    resp[3] = (uint8_t)(0x80 | (q[3] & 0x01));
    memcpy(resp + 12, q + 12, qlen);
    size_t rlen = 12 + qlen;

    if (qtype == 1 && qclass == 1) {
        resp[6] = 0;
        resp[7] = 1;
        resp[rlen++] = 0xc0;
        resp[rlen++] = 0x0c;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x01;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x01;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x01;
        resp[rlen++] = 0x00;
        resp[rlen++] = 0x04;
        resp[rlen++] = 127;
        resp[rlen++] = 0;
        resp[rlen++] = 0;
        resp[rlen++] = 1;
    }
    sendto(fd, resp, rlen, 0, (struct sockaddr *)&from, flen);
}

static void *dns_thread(void *arg) {
    int fd = (int)(intptr_t)arg;
    while (g_running) {
        dns_handle_packet(fd);
    }
    close(fd);
    return NULL;
}

static int listen_dns(int port) {
    int fd = socket(AF_INET, SOCK_DGRAM, 0);
    if (fd < 0) return -1;
    struct sockaddr_in sa;
    memset(&sa, 0, sizeof(sa));
    sa.sin_family = AF_INET;
    sa.sin_port = htons((uint16_t)port);
    sa.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    if (bind(fd, (struct sockaddr *)&sa, sizeof(sa)) != 0) {
        close(fd);
        return -1;
    }
    return fd;
}

/* ------------------------------------------------------------------ */
/* Local listeners                                                     */
/* ------------------------------------------------------------------ */

static int listen_local(int port) {
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) return -1;
    int one = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));
    struct sockaddr_in sa;
    memset(&sa, 0, sizeof(sa));
    sa.sin_family = AF_INET;
    sa.sin_port = htons((uint16_t)port);
    sa.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    if (bind(fd, (struct sockaddr *)&sa, sizeof(sa)) != 0 || listen(fd, 16) != 0) {
        close(fd);
        return -1;
    }
    return fd;
}

static void *usb_listen_thread(void *arg) {
    int lfd = (int)(intptr_t)arg;
    while (g_running) {
        int fd = accept(lfd, NULL, NULL);
        if (fd < 0) {
            if (errno == EINTR) continue;
            break;
        }
        set_timeouts(fd, -1, 15);
        /* A new host connection supersedes any previous one. */
        pthread_mutex_lock(&g_usb_lock);
        int old = g_usb_fd;
        g_usb_fd = -1;
        g_usb_epoch++;
        pthread_mutex_unlock(&g_usb_lock);
        if (old >= 0) {
            shutdown(old, SHUT_RDWR);
        }
        close_all_streams();
        clear_active();
        restore_system_proxy();
        pthread_t t;
        if (pthread_create(&t, NULL, usb_session_thread, (void *)(intptr_t)fd) == 0) {
            pthread_detach(t);
        } else {
            close(fd);
        }
    }
    close(lfd);
    return NULL;
}

static int connect_host(const char *host, int port) {
    char portstr[16];
    snprintf(portstr, sizeof(portstr), "%d", port);
    struct addrinfo hints, *res = NULL;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    if (getaddrinfo(host, portstr, &hints, &res) != 0) return -1;
    int fd = -1;
    for (struct addrinfo *ai = res; ai; ai = ai->ai_next) {
        fd = socket(ai->ai_family, ai->ai_socktype, ai->ai_protocol);
        if (fd < 0) continue;
        if (connect(fd, ai->ai_addr, ai->ai_addrlen) == 0) break;
        close(fd);
        fd = -1;
    }
    freeaddrinfo(res);
    if (fd >= 0) set_timeouts(fd, 30, 30);
    return fd;
}

struct copy_arg {
    int from;
    int to;
};

static void *copy_fd_thread(void *p) {
    struct copy_arg *a = (struct copy_arg *)p;
    char buf[IO_BUF];
    for (;;) {
        ssize_t n = recv(a->from, buf, sizeof(buf), 0);
        if (n < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (n == 0) break;
        if (write_full(a->to, buf, (size_t)n) != 0) break;
    }
    shutdown(a->to, SHUT_WR);
    free(a);
    return NULL;
}

static void relay_fds(int a, int b) {
    struct copy_arg *arg = (struct copy_arg *)malloc(sizeof(*arg));
    if (!arg) return;
    arg->from = b;
    arg->to = a;
    pthread_t t;
    if (pthread_create(&t, NULL, copy_fd_thread, arg) != 0) {
        free(arg);
        return;
    }
    struct copy_arg *arg2 = (struct copy_arg *)malloc(sizeof(*arg2));
    if (arg2) {
        arg2->from = a;
        arg2->to = b;
        copy_fd_thread(arg2);
    }
    pthread_join(t, NULL);
}

/* Minimal HTTP proxy fallback used when the host tunnel is absent (for
 * example while the user temporarily turns Wi-Fi on). */
static int http_direct(int cfd) {
    char buf[65536];
    size_t used = 0;
    while (used < sizeof(buf) - 1) {
        ssize_t n = recv(cfd, buf + used, sizeof(buf) - 1 - used, 0);
        if (n < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        if (n == 0) return -1;
        used += (size_t)n;
        buf[used] = 0;
        if (strstr(buf, "\r\n\r\n")) break;
    }
    char method[16], target[2048], version[16];
    if (sscanf(buf, "%15s %2047s %15s", method, target, version) != 3) return -1;

    char host[256] = {0};
    int port = 80;
    char *path = NULL;
    if (strcasecmp(method, "CONNECT") == 0) {
        if (sscanf(target, "%255[^:]:%d", host, &port) != 2) {
            snprintf(host, sizeof(host), "%s", target);
            port = 443;
        }
    } else if (strncasecmp(target, "http://", 7) == 0) {
        char *hp = target + 7;
        path = strchr(hp, '/');
        if (path) *path++ = 0;
        else path = "/";
        if (sscanf(hp, "%255[^:]:%d", host, &port) != 2) snprintf(host, sizeof(host), "%s", hp);
        char *save = NULL;
        char *lines = strstr(buf, "\r\n");
        if (!lines) return -1;
        lines += 2;
        char rebuilt[65536];
        int head = snprintf(rebuilt, sizeof(rebuilt), "%s /%s %s\r\n%s", method, path, version, lines);
        if (head <= 0) return -1;
        int up = connect_host(host, port);
        if (up < 0) {
            const char *err = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
            write_full(cfd, err, strlen(err));
            return -1;
        }
        if (write_full(up, rebuilt, (size_t)head) != 0) {
            close(up);
            return -1;
        }
        save = NULL;
        (void)save;
        relay_fds(cfd, up);
        close(up);
        return 0;
    } else {
        const char *h = ci_strstr(buf, "\r\nHost:");
        if (h) {
            h += 7;
            while (*h == ' ') h++;
            char *e = strstr(h, "\r\n");
            if (e) {
                size_t n = (size_t)(e - h);
                if (n >= sizeof(host)) n = sizeof(host) - 1;
                memcpy(host, h, n);
                host[n] = 0;
                char *colon = strchr(host, ':');
                if (colon) {
                    *colon = 0;
                    port = atoi(colon + 1);
                }
            }
        }
        path = "/";
    }

    if (!host[0]) return -1;
    if (strcasecmp(method, "CONNECT") == 0) {
        int up = connect_host(host, port);
        if (up < 0) {
            const char *err = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
            write_full(cfd, err, strlen(err));
            return -1;
        }
        const char *ok = "HTTP/1.1 200 Connection established\r\n\r\n";
        write_full(cfd, ok, strlen(ok));
        char *hdr_end = strstr(buf, "\r\n\r\n");
        if (hdr_end) {
            size_t hlen = (size_t)(hdr_end - buf) + 4;
            if (used > hlen && write_full(up, buf + hlen, used - hlen) != 0) {
                close(up);
                return -1;
            }
        }
        relay_fds(cfd, up);
        close(up);
        return 0;
    }

    int up = connect_host(host, port);
    if (up < 0) {
        const char *err = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
        write_full(cfd, err, strlen(err));
        return -1;
    }
    if (write_full(up, buf, used) != 0) {
        close(up);
        return -1;
    }
    relay_fds(cfd, up);
    close(up);
    return 0;
}

static int socks_direct(int cfd) {
    uint8_t hdr[2], methods[32], req[4];
    if (read_full(cfd, hdr, 2) != 0 || hdr[0] != 5) return -1;
    int n = hdr[1];
    if (n > (int)sizeof(methods)) n = sizeof(methods);
    if (read_full(cfd, methods, (size_t)n) != 0) return -1;
    uint8_t ok[2] = {5, 0};
    if (write_full(cfd, ok, 2) != 0) return -1;
    if (read_full(cfd, req, 4) != 0 || req[0] != 5 || req[1] != 1) return -1;
    char host[256];
    if (req[3] == 1) {
        uint8_t ip[4];
        if (read_full(cfd, ip, 4) != 0) return -1;
        snprintf(host, sizeof(host), "%u.%u.%u.%u", ip[0], ip[1], ip[2], ip[3]);
    } else if (req[3] == 3) {
        uint8_t l;
        if (read_full(cfd, &l, 1) != 0) return -1;
        if ((size_t)l >= sizeof(host)) return -1;
        if (read_full(cfd, host, l) != 0) return -1;
        host[l] = 0;
    } else {
        return -1;
    }
    uint8_t pb[2];
    if (read_full(cfd, pb, 2) != 0) return -1;
    int port = (pb[0] << 8) | pb[1];
    int up = connect_host(host, port);
    if (up < 0) {
        uint8_t fail[10] = {5, 5, 0, 1, 0, 0, 0, 0, 0, 0};
        write_full(cfd, fail, sizeof(fail));
        return -1;
    }
    uint8_t win[10] = {5, 0, 0, 1, 0, 0, 0, 0, 0, 0};
    write_full(cfd, win, sizeof(win));
    relay_fds(cfd, up);
    close(up);
    return 0;
}

struct client_arg {
    int fd;
    uint8_t mode;
};

static void *client_thread(void *arg) {
    struct client_arg *ca = (struct client_arg *)arg;
    int cfd = ca->fd;
    uint8_t mode = ca->mode;
    free(ca);

    int usb = -1;
    pthread_mutex_lock(&g_usb_lock);
    usb = g_usb_fd;
    pthread_mutex_unlock(&g_usb_lock);

    if (usb >= 0) {
        uint32_t id;
        pthread_mutex_lock(&g_streams_lock);
        id = g_next_stream;
        g_next_stream += 2;
        pthread_mutex_unlock(&g_streams_lock);
        struct stream *st = stream_new(id, cfd, mode, "", 0);
        if (st) {
            uint8_t openbuf[8];
            openbuf[0] = mode;
            if (send_frame(usb, T_OPEN, id, openbuf, 1) == 0) {
                if (stream_wait_open(st, 8) && !st->closed) {
                    char buf[IO_BUF];
                    for (;;) {
                        ssize_t n = recv(cfd, buf, sizeof(buf), 0);
                        if (n < 0) {
                            if (errno == EINTR) continue;
                            break;
                        }
                        if (n == 0) {
                            send_frame(usb, T_FIN, id, NULL, 0);
                            break;
                        }
                        if (send_frame(usb, T_DATA, id, buf, (uint32_t)n) != 0) break;
                    }
                    send_frame(usb, T_CLOSE, id, NULL, 0);
                    stream_close_fd(st);
                    stream_unref(st);
                    close(cfd);
                    return NULL;
                }
            }
            send_frame(usb, T_CLOSE, id, NULL, 0);
            stream_close_fd(st);
            stream_unref(st);
            st = NULL;
        }
    }

    /* No host, or the host did not accept the stream: fall back to a direct
     * local proxy (works whenever Wi-Fi happens to be on). */
    if (mode == M_HTTP) http_direct(cfd);
    else socks_direct(cfd);
    close(cfd);
    return NULL;
}

static void spawn_client(int fd, uint8_t mode) {
    set_timeouts(fd, 30, 30);
    struct client_arg *ca = (struct client_arg *)malloc(sizeof(*ca));
    if (!ca) {
        close(fd);
        return;
    }
    ca->fd = fd;
    ca->mode = mode;
    pthread_t t;
    if (pthread_create(&t, NULL, client_thread, ca) == 0) pthread_detach(t);
    else {
        free(ca);
        close(fd);
    }
}

struct listen_arg {
    int fd;
    uint8_t mode;
};

static void *listen_thread(void *arg) {
    struct listen_arg *la = (struct listen_arg *)arg;
    int lfd = la->fd;
    uint8_t mode = la->mode;
    free(la);
    while (g_running) {
        int fd = accept(lfd, NULL, NULL);
        if (fd < 0) {
            if (errno == EINTR) continue;
            break;
        }
        spawn_client(fd, mode);
    }
    close(lfd);
    return NULL;
}

/* ------------------------------------------------------------------ */
/* Main                                                                */
/* ------------------------------------------------------------------ */

static void on_signal(int sig) {
    (void)sig;
    g_running = 0;
    clear_active();
    restore_system_proxy();
    _exit(0);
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
    signal(SIGPIPE, SIG_IGN);
    signal(SIGTERM, on_signal);
    signal(SIGINT, on_signal);

    const char *state = getenv("CABLENET_STATE_DIR");
    if (!state || !*state) state = "/var/mobile/Media/CableNet";
    snprintf(g_state_dir, sizeof(g_state_dir), "%s", state);
    if (mkdir(g_state_dir, 0755) != 0 && errno != EEXIST) {
        snprintf(g_state_dir, sizeof(g_state_dir), "/tmp/cablenet");
        mkdir(g_state_dir, 0755);
    }
    snprintf(g_active_path, sizeof(g_active_path), "%s/active", g_state_dir);
    snprintf(g_action_path, sizeof(g_action_path), "%s/action", g_state_dir);
    snprintf(g_log_path, sizeof(g_log_path), "%s/cablenetd.log", g_state_dir);

    if (argc > 1 && strcmp(argv[1], "--restore") == 0) {
        cn_system_proxy_restore(g_state_dir);
        return 0;
    }

    g_usb_port = env_int("CABLENET_USB_PORT", DEFAULT_USB_PORT);
    g_http_port = env_int("CABLENET_HTTP_PORT", DEFAULT_HTTP_PORT);
    g_socks_port = env_int("CABLENET_SOCKS_PORT", DEFAULT_SOCKS_PORT);
    int dns_port = env_int("CABLENET_DNS_PORT", 53);
    g_action_seq = (uint64_t)time(NULL) * 1000;
    if (getenv("CABLENET_NO_SYSTEM_PROXY") && strcmp(getenv("CABLENET_NO_SYSTEM_PROXY"), "0") != 0) {
        g_use_system_proxy = 0;
    }

    if (g_use_system_proxy) cn_system_proxy_restore(g_state_dir);
    umask(0);
    logmsg("cablenetd %s starting (usb=%d http=%d socks=%d state=%s)",
           CN_VERSION, g_usb_port, g_http_port, g_socks_port, g_state_dir);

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

    while (g_running) pause();
    clear_active();
    return 0;
}
