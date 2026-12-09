/* cn-reach: print SCNetworkReachability flags for diagnostic use. */
#include <SystemConfiguration/SystemConfiguration.h>
#include <arpa/inet.h>
#include <netinet/in.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>

static void show(const char *label, SCNetworkReachabilityRef r) {
    if (!r) {
        printf("%-24s create failed\n", label);
        return;
    }
    SCNetworkReachabilityFlags f = 0;
    Boolean ok = SCNetworkReachabilityGetFlags(r, &f);
    printf("%-24s ok=%d flags=0x%08x reachable=%d connreq=%d ondemand=%d ontr=%d direct=%d local=%d wwan=%d\n",
           label, ok, f,
           (f & kSCNetworkReachabilityFlagsReachable) != 0,
           (f & kSCNetworkReachabilityFlagsConnectionRequired) != 0,
           (f & kSCNetworkReachabilityFlagsConnectionOnDemand) != 0,
           (f & kSCNetworkReachabilityFlagsConnectionOnTraffic) != 0,
           (f & kSCNetworkReachabilityFlagsIsDirect) != 0,
           (f & kSCNetworkReachabilityFlagsIsLocalAddress) != 0,
           (f & kSCNetworkReachabilityFlagsIsWWAN) != 0);
    CFRelease(r);
}

static void addr(const char *ip) {
    struct sockaddr_in sa;
    memset(&sa, 0, sizeof(sa));
    sa.sin_family = AF_INET;
    sa.sin_len = sizeof(sa);
    inet_pton(AF_INET, ip, &sa.sin_addr);
    SCNetworkReachabilityRef r = SCNetworkReachabilityCreateWithAddress(NULL, (struct sockaddr *)&sa);
    char label[64];
    snprintf(label, sizeof(label), "addr %s", ip);
    show(label, r);
}

static void name(const char *host) {
    SCNetworkReachabilityRef r = SCNetworkReachabilityCreateWithName(NULL, host);
    char label[128];
    snprintf(label, sizeof(label), "name %s", host);
    show(label, r);
}

int main(int argc, char **argv) {
    addr("0.0.0.0");
    addr("8.8.8.8");
    addr("127.0.0.1");
    addr("192.168.1.1");
    if (argc > 1) {
        for (int i = 1; i < argc; i++) name(argv[i]);
    } else {
        name("example.com");
    }
    return 0;
}
