#include "tetherbackd.h"

/* Open a DNS stream to the host and return its answer. Returns -1 when the
 * host is absent or does not answer, so the caller can fall back to the old
 * synthetic 127.0.0.1 reply. */
static int dns_forward(const uint8_t *q, size_t qlen, uint8_t *out, size_t cap) {
    int usb = -1;
    pthread_mutex_lock(&g_usb_lock);
    usb = g_usb_fd;
    pthread_mutex_unlock(&g_usb_lock);
    if (usb < 0 || qlen == 0 || qlen > 4096) return -1;

    uint32_t id;
    pthread_mutex_lock(&g_streams_lock);
    id = g_next_stream;
    g_next_stream += 2;
    pthread_mutex_unlock(&g_streams_lock);

    int sv[2];
    if (socketpair(AF_UNIX, SOCK_STREAM, 0, sv) != 0) return -1;
    struct stream *st = stream_new(id, sv[0], M_DNS, "", 0);
    if (!st) {
        close(sv[0]);
        close(sv[1]);
        return -1;
    }

    uint8_t mode = M_DNS;
    int ok = 0;
    if (send_frame(usb, T_OPEN, id, &mode, 1) == 0 &&
        stream_wait_open(st, 8) &&
        send_frame(usb, T_DATA, id, q, (uint32_t)qlen) == 0 &&
        send_frame(usb, T_FIN, id, NULL, 0) == 0) {
        ok = 1;
    }

    int got = -1;
    if (ok) {
        set_timeouts(sv[1], 4, 4);
        size_t off = 0;
        while (off < cap) {
            ssize_t n = recv(sv[1], out + off, cap - off, 0);
            if (n < 0) {
                if (errno == EINTR) continue;
                break;
            }
            if (n == 0) break;
            off += (size_t)n;
        }
        if (off >= 12) got = (int)off;
    }

    send_frame(usb, T_CLOSE, id, NULL, 0);
    stream_close_fd(st);
    stream_unref(st);
    close(sv[1]);
    return got;
}

static void dns_answer(int fd, const uint8_t *q, size_t n,
                       const struct sockaddr_in *from, socklen_t flen) {
    if (n < 12) return;
    size_t off = 12;
    while (off < n) {
        uint8_t l = q[off];
        if (l == 0) { off++; break; }
        if ((l & 0xc0) != 0) return;
        off += (size_t)l + 1;
        if (off > n) return;
    }
    if (off + 4 > n) return;
    uint16_t qtype = (uint16_t)((q[off] << 8) | q[off + 1]);
    uint16_t qclass = (uint16_t)((q[off + 2] << 8) | q[off + 3]);

    uint8_t fwd[4096];
    int got = dns_forward(q, n, fwd, sizeof(fwd));
    if (got > 0) {
        sendto(fd, fwd, (size_t)got, 0, (const struct sockaddr *)from, flen);
        return;
    }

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
    sendto(fd, resp, rlen, 0, (const struct sockaddr *)from, flen);
}

struct dns_job {
    int fd;
    uint8_t q[1500];
    size_t n;
    struct sockaddr_in from;
    socklen_t flen;
};

static int g_dns_jobs = 0;

static void *dns_job_thread(void *arg) {
    struct dns_job *j = (struct dns_job *)arg;
    dns_answer(j->fd, j->q, j->n, &j->from, j->flen);
    free(j);
    __sync_sub_and_fetch(&g_dns_jobs, 1);
    return NULL;
}

static void dns_handle_packet(int fd) {
    struct dns_job *j = (struct dns_job *)malloc(sizeof(*j));
    if (!j) return;
    j->fd = fd;
    j->flen = sizeof(j->from);
    ssize_t n = recvfrom(fd, j->q, sizeof(j->q), 0,
                         (struct sockaddr *)&j->from, &j->flen);
    if (n < 12) {
        free(j);
        return;
    }
    j->n = (size_t)n;
    if (__sync_add_and_fetch(&g_dns_jobs, 1) > 64) {
        __sync_sub_and_fetch(&g_dns_jobs, 1);
        free(j);
        return;
    }
    pthread_t t;
    if (pthread_create(&t, NULL, dns_job_thread, j) == 0) {
        pthread_detach(t);
    } else {
        __sync_sub_and_fetch(&g_dns_jobs, 1);
        free(j);
    }
}

void *dns_thread(void *arg) {
    int fd = (int)(intptr_t)arg;
    while (g_running) {
        dns_handle_packet(fd);
    }
    close(fd);
    return NULL;
}

int listen_dns(int port) {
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

int listen_local(int port) {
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


/* ------------------------------------------------------------------ */
/* Root CA installation for terminal TLS (curl, apt, git)              */
/* ------------------------------------------------------------------ */

#define TB_CA_MARK_BEGIN "# TetherBack CA begin"
#define TB_CA_MARK_END   "# TetherBack CA end"
#define TB_CA_MAX (4u << 20)

static const char *tb_ca_bundles[] = {
    "/etc/ssl/certs/ca-certificates.crt",
    "/usr/lib/ssl/certs/ca-certificates.crt",
    "/etc/ssl/cert.pem",
    "/usr/local/etc/openssl/cert.pem",
    NULL
};

static int tb_contains(const char *hay, size_t n, const char *needle) {
    size_t nl = strlen(needle);
    if (nl == 0 || n < nl) return 0;
    for (size_t i = 0; i + nl <= n; i++) {
        if (memcmp(hay + i, needle, nl) == 0) return 1;
    }
    return 0;
}

static int tb_write_atomic(const char *path, const char *data, size_t len) {
    char tmp[PATH_MAX];
    if (snprintf(tmp, sizeof(tmp), "%s.tetherback.tmp", path) >= (int)sizeof(tmp)) return -1;
    int fd = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd < 0) return -1;
    size_t off = 0;
    while (off < len) {
        ssize_t n = write(fd, data + off, len - off);
        if (n < 0) {
            if (errno == EINTR) continue;
            close(fd);
            unlink(tmp);
            return -1;
        }
        off += (size_t)n;
    }
    fsync(fd);
    close(fd);
    if (rename(tmp, path) != 0) {
        unlink(tmp);
        return -1;
    }
    return 0;
}

static char *tb_read_file(const char *path, size_t *outLen) {
    int fd = open(path, O_RDONLY);
    if (fd < 0) return NULL;
    struct stat st;
    if (fstat(fd, &st) != 0 || st.st_size < 0 || (size_t)st.st_size > TB_CA_MAX) {
        close(fd);
        return NULL;
    }
    size_t len = (size_t)st.st_size;
    char *buf = (char *)malloc(len + 1);
    if (!buf) {
        close(fd);
        return NULL;
    }
    size_t off = 0;
    while (off < len) {
        ssize_t n = read(fd, buf + off, len - off);
        if (n < 0) {
            if (errno == EINTR) continue;
            free(buf);
            close(fd);
            return NULL;
        }
        if (n == 0) break;
        off += (size_t)n;
    }
    close(fd);
    buf[off] = 0;
    *outLen = off;
    return buf;
}

/* Remove previously installed marker blocks so a rotated CA does not leave
 * stale roots behind. */
static size_t tb_strip_ca_block(const char *in, size_t n, char *out, size_t cap) {
    size_t o = 0;
    const char *p = in, *end = in + n;
    int skip = 0;
    while (p < end) {
        const char *nl = (const char *)memchr(p, '\n', (size_t)(end - p));
        size_t ll = nl ? (size_t)(nl - p + 1) : (size_t)(end - p);
        if (ll >= strlen(TB_CA_MARK_BEGIN) && strncmp(p, TB_CA_MARK_BEGIN, strlen(TB_CA_MARK_BEGIN)) == 0) {
            skip = 1;
        } else if (ll >= strlen(TB_CA_MARK_END) && strncmp(p, TB_CA_MARK_END, strlen(TB_CA_MARK_END)) == 0) {
            skip = 0;
        } else if (!skip) {
            if (o + ll > cap) return 0;
            memcpy(out + o, p, ll);
            o += ll;
        }
        p += ll;
    }
    return o;
}

int tb_install_ca(const char *pem, size_t len) {
    if (!pem || len < 64 || len > 16384) return -1;
    if (!tb_contains(pem, len, "BEGIN CERTIFICATE")) return -1;

    mkdir("/etc/ssl", 0755);
    mkdir("/etc/ssl/certs", 0755);
    if (tb_write_atomic("/etc/ssl/certs/tetherback-ca.crt", pem, len) != 0) return -1;

    size_t blen = strlen(TB_CA_MARK_BEGIN) + 1 + len + 1 + strlen(TB_CA_MARK_END) + 1;
    char *block = (char *)malloc(blen + 1);
    if (!block) return -1;
    int bn = snprintf(block, blen + 1, "%s\n%.*s%s%s\n", TB_CA_MARK_BEGIN,
                      (int)len, pem, (len && pem[len - 1] == '\n') ? "" : "\n", TB_CA_MARK_END);
    if (bn < 0 || (size_t)bn > blen) {
        free(block);
        return -1;
    }
    size_t blockLen = (size_t)bn;

    int updated = 0;
    for (int i = 0; tb_ca_bundles[i]; i++) {
        size_t oldLen = 0;
        char *old = tb_read_file(tb_ca_bundles[i], &oldLen);
        if (!old) continue;
        char *clean = (char *)malloc(oldLen + blockLen + 2);
        if (!clean) {
            free(old);
            continue;
        }
        size_t cleanLen = tb_strip_ca_block(old, oldLen, clean, oldLen);
        free(old);
        if (cleanLen + blockLen + 2 > oldLen + blockLen + 2) {
            free(clean);
            continue;
        }
        if (cleanLen > 0 && clean[cleanLen - 1] != '\n') clean[cleanLen++] = '\n';
        memcpy(clean + cleanLen, block, blockLen);
        cleanLen += blockLen;
        if (tb_write_atomic(tb_ca_bundles[i], clean, cleanLen) == 0) updated++;
        free(clean);
    }

    if (updated == 0) {
        /* No public bundle exists on this device. Create the common paths so
         * tunneled TLS verifies against the TetherBack CA. */
        if (tb_write_atomic("/etc/ssl/certs/ca-certificates.crt", block, blockLen) == 0) updated++;
        if (access("/etc/ssl/cert.pem", F_OK) != 0 &&
            tb_write_atomic("/etc/ssl/cert.pem", block, blockLen) == 0) updated++;
    }
    free(block);
    return updated > 0 ? 0 : -1;
}

void *usb_listen_thread(void *arg) {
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
        else path = "";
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

void *listen_thread(void *arg) {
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

