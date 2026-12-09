#include "tetherbackd.h"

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

