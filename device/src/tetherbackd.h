#ifndef TETHERBACKD_H
#define TETHERBACKD_H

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

#include "TetherBackSystemProxy.h"

#ifndef PATH_MAX
#define PATH_MAX 4096
#endif
#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif

#define TB_VERSION "1.0"
#define DEFAULT_USB_PORT 62080
#define DEFAULT_HTTP_PORT 8080
#define DEFAULT_SOCKS_PORT 1080
#define MAX_PAYLOAD (4u << 20)
#define MAX_DATA (32u << 10)
#define IO_BUF (16u << 10)
#define DEB_MAX (256u << 20)

enum {
    T_HELLO = 0x01, T_HELLO_ACK = 0x02,
    T_OPEN = 0x10, T_OPEN_OK = 0x11, T_OPEN_ERR = 0x12,
    T_DATA = 0x20, T_FIN = 0x21, T_CLOSE = 0x22,
    T_PING = 0x30, T_PONG = 0x31, T_CONTROL = 0x40,
};

enum { M_HTTP = 0x01, M_SOCKS = 0x02, M_DEB = 0x03, M_FILE = 0x04, M_DNS = 0x05 };

struct listen_arg {
    int fd;
    uint8_t mode;
};

struct stream {
    uint32_t id;
    int fd;
    int host_open;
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

extern const uint8_t kMagic[4];
extern int g_usb_port, g_http_port, g_socks_port;
extern int g_usb_fd;
extern unsigned long g_usb_epoch;
extern pthread_mutex_t g_usb_lock, g_streams_lock, g_log_lock;
extern struct stream *g_streams;
extern uint32_t g_next_stream;
extern volatile sig_atomic_t g_running;
extern char g_state_dir[PATH_MAX], g_active_path[PATH_MAX], g_action_path[PATH_MAX], g_log_path[PATH_MAX];
extern uint64_t g_action_seq;
extern volatile time_t g_last_host_frame;
extern int g_stream_count;
extern int g_verbose;
extern int g_use_system_proxy;
extern volatile int g_proxy_applied;
extern pthread_mutex_t g_proxy_lock;

void logmsg(const char *fmt, ...);
int send_frame(int fd, uint8_t type, uint32_t stream, const void *data, uint32_t len);
struct stream *stream_new(uint32_t id, int fd, uint8_t mode, const char *target, int host_open);
struct stream *stream_lookup_ref(uint32_t id);
void stream_close_fd(struct stream *st);
void stream_unref(struct stream *st);
int stream_wait_open(struct stream *st, int seconds);
void close_all_streams(void);
void tb_notify_init(void);
void touch_active(void);
void clear_active(void);
void restore_system_proxy(void);
void *usb_session_thread(void *arg);
int listen_local(int port);
int listen_dns(int port);
int tb_install_ca(const char *pem, size_t len);
void *usb_listen_thread(void *arg);
void *listen_thread(void *arg);
void *dns_thread(void *arg);
void set_timeouts(int fd, int recv_sec, int send_sec);
int write_full(int fd, const void *buf, size_t len);
int read_full(int fd, void *buf, size_t len);
const char *ci_strstr(const char *hay, const char *needle);

#endif
