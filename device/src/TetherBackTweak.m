/*
 * TetherBack.dylib - MobileSubstrate tweak for 32-bit iOS 3.1-9.3.6
 *
 * When tetherbackd has an active USB tunnel, this tweak:
 *   1. reports the network as reachable to SCNetworkReachability clients;
 *   2. points CFNetwork / NSURLConnection / Safari at the local HTTP proxy;
 *   3. presents a Wi-Fi-like association for apps that require Wi-Fi;
 *   4. provides a clipboard bridge from the host.
 *
 * When the tunnel goes away (active file removed or stale), every hook falls
 * back to the original implementation within half a second.
 */

#import <Foundation/Foundation.h>
#import <SystemConfiguration/SystemConfiguration.h>
#import <CFNetwork/CFNetwork.h>
#include <dlfcn.h>
#include <notify.h>
#include <mach-o/dyld.h>
#include <objc/runtime.h>
#include <pthread.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/sysctl.h>
#include <sys/utsname.h>
#include <unistd.h>
#include <time.h>

typedef void (*MSHookFunction_t)(void *symbol, void *replace, void **result);

static MSHookFunction_t g_MSHookFunction = NULL;
static Boolean g_enabled = true;
static int g_proxyPort = 8080;
static const char *kStateDir = "/var/mobile/Media/TetherBack";
static char g_activePath[512];
static char g_actionPath[512];
static char g_logPath[512];

static pthread_mutex_t g_proxyLock = PTHREAD_MUTEX_INITIALIZER;
static CFDictionaryRef g_proxyDict = NULL;

static volatile int g_cachedActive = 0;
static volatile time_t g_lastActiveCheck = 0;
static int g_notifyToken = -1;

#define TB_NOTIFY_ACTIVE "com.n4vxn.tetherback.active"

/* iPhone OS 3.1.3 / armv6 private symbols. These are local symbols in the
 * shipped dylibs, so dlsym cannot find them; resolve the image and add the
 * verified offsets. This path is gated to Darwin 9/armv6 and is skipped on
 * iOS 7-9, where the public symbols are used instead. Thumb functions carry
 * the low bit in the call address. */
#define TB_CF_PRIVATE_OFFSET 0xcc18
#define TB_SC_PRIVATE_OFFSET 0x17c28

static void *tb_image_base(const char *needle) {
    uint32_t count = _dyld_image_count();
    for (uint32_t i = 0; i < count; i++) {
        const char *name = _dyld_get_image_name(i);
        if (name && strstr(name, needle)) {
            return (void *)_dyld_get_image_header(i);
        }
    }
    return NULL;
}

static int tb_private_offsets_ok(void) {
    struct utsname u;
    if (uname(&u) != 0) return 0;
    /* Darwin 9.x == iPhone OS 3.x. */
    if (u.release[0] != '9') return 0;
    int subtype = 0;
    size_t len = sizeof(subtype);
    if (sysctlbyname("hw.cpusubtype", &subtype, &len, NULL, 0) == 0) {
        if (subtype != 6 && subtype != 0) return 0; /* armv6 only */
    }
    return 1;
}

static void tblog(NSString *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    NSString *msg = [[NSString alloc] initWithFormat:fmt arguments:ap];
    va_end(ap);
    if (!msg) return;
    FILE *f = fopen(g_logPath, "a");
    if (f) {
        struct stat st;
        if (fstat(fileno(f), &st) == 0 && st.st_size > 262144) {
            ftruncate(fileno(f), 0);
        }
        fprintf(f, "%ld %s\n", (long)time(NULL), [msg UTF8String]);
        fclose(f);
    }
    [msg release];
}

static void tb_read_prefs(void) {
    CFStringRef app = CFSTR("com.n4vxn.tetherback");
    CFPropertyListRef v = CFPreferencesCopyAppValue(CFSTR("Enabled"), app);
    if (v) {
        g_enabled = (CFGetTypeID(v) == CFBooleanGetTypeID()) ? CFBooleanGetValue(v) : true;
        CFRelease(v);
    }
    v = CFPreferencesCopyAppValue(CFSTR("ProxyPort"), app);
    if (v) {
        if (CFGetTypeID(v) == CFNumberGetTypeID()) {
            int p = 0;
            CFNumberGetValue(v, kCFNumberIntType, &p);
            if (p > 0 && p < 65536) g_proxyPort = p;
        }
        CFRelease(v);
    }
}

typedef SCDynamicStoreRef (*TBStoreCreate_t)(CFAllocatorRef, CFStringRef, SCDynamicStoreCallBack, SCDynamicStoreContext *);
typedef CFPropertyListRef (*TBStoreCopyValue_t)(SCDynamicStoreRef, CFStringRef);

static int tb_configd_active(void) {
    static SCDynamicStoreRef store = NULL;
    static TBStoreCreate_t create_fn = NULL;
    static TBStoreCopyValue_t copy_fn = NULL;
    static int tried = 0;
    if (!tried) {
        tried = 1;
        create_fn = (TBStoreCreate_t)dlsym(RTLD_DEFAULT, "SCDynamicStoreCreate");
        copy_fn = (TBStoreCopyValue_t)dlsym(RTLD_DEFAULT, "SCDynamicStoreCopyValue");
        if (create_fn) {
            store = create_fn(kCFAllocatorDefault, CFSTR("TetherBackTweak"), NULL, NULL);
        }
    }
    if (!store || !copy_fn) return 0;
    CFPropertyListRef v = copy_fn(store, CFSTR("State:/Network/Global/Proxies"));
    if (!v) return 0;
    int active = 0;
    if (CFGetTypeID(v) == CFDictionaryGetTypeID()) {
        CFStringRef proxy = (CFStringRef)CFDictionaryGetValue((CFDictionaryRef)v, CFSTR("HTTPProxy"));
        active = proxy && CFGetTypeID(proxy) == CFStringGetTypeID() &&
                 CFStringCompare(proxy, CFSTR("127.0.0.1"), 0) == kCFCompareEqualTo;
    }
    CFRelease(v);
    return active;
}

static int tb_active(void) {
    if (!g_enabled) return 0;
    time_t now = time(NULL);
    if (now - g_lastActiveCheck < 1 && now >= g_lastActiveCheck) {
        return g_cachedActive;
    }
    g_lastActiveCheck = now;

    /* Darwin notify state is readable from sandboxed apps. The active file
     * under /var/mobile/Media is not readable by iOS 7+ app containers. */
    if (g_notifyToken >= 0) {
        uint64_t state = 0;
        if (notify_get_state(g_notifyToken, &state) == 0 && state != 0) {
            g_cachedActive = 1;
            return 1;
        }
    }

    /* configd is readable from app sandboxes and also works if a root daemon
     * and a mobile app cannot share notify state. */
    if (tb_configd_active()) {
        g_cachedActive = 1;
        return 1;
    }

    /* Compatibility fallback for older daemons and older iOS releases. */
    struct stat st;
    int active = 0;
    if (stat(g_activePath, &st) == 0) {
        if (now - st.st_mtime < 12) active = 1;
    }
    g_cachedActive = active;
    return active;
}

static CFMutableDictionaryRef tb_build_proxy_dict(void) {
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    int one = 1, zero = 0;
    CFNumberRef n1 = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &one);
    CFNumberRef n0 = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &zero);
    CFNumberRef port = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &g_proxyPort);
    CFStringRef host = CFStringCreateWithCString(kCFAllocatorDefault, "127.0.0.1", kCFStringEncodingUTF8);
    CFMutableArrayRef ex = CFArrayCreateMutable(kCFAllocatorDefault, 0, &kCFTypeArrayCallBacks);
    CFArrayAppendValue(ex, CFSTR("localhost"));
    CFArrayAppendValue(ex, CFSTR("127.0.0.1"));
    CFArrayAppendValue(ex, CFSTR("::1"));
    CFArrayAppendValue(ex, CFSTR("*.local"));

    CFDictionarySetValue(d, CFSTR("HTTPEnable"), n1);
    CFDictionarySetValue(d, CFSTR("HTTPProxy"), host);
    CFDictionarySetValue(d, CFSTR("HTTPPort"), port);
    CFDictionarySetValue(d, CFSTR("HTTPSEnable"), n1);
    CFDictionarySetValue(d, CFSTR("HTTPSProxy"), host);
    CFDictionarySetValue(d, CFSTR("HTTPSPort"), port);
    CFDictionarySetValue(d, CFSTR("SOCKSEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ProxyAutoConfigEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ProxyAutoDiscoveryEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ExcludeSimpleHostnames"), n0);
    CFDictionarySetValue(d, CFSTR("ExceptionsList"), ex);

    CFRelease(n1);
    CFRelease(n0);
    CFRelease(port);
    CFRelease(host);
    CFRelease(ex);
    return d;
}

static CFDictionaryRef tb_proxy_settings(void) {
    CFDictionaryRef out = NULL;
    pthread_mutex_lock(&g_proxyLock);
    if (!g_proxyDict) {
        g_proxyDict = tb_build_proxy_dict();
    }
    if (g_proxyDict) {
        out = (CFDictionaryRef)CFRetain(g_proxyDict);
    }
    pthread_mutex_unlock(&g_proxyLock);
    return out;
}

/* ------------------------------------------------------------------ */
/* Hooks                                                               */
/* ------------------------------------------------------------------ */

static Boolean (*orig_reach_flags)(SCNetworkReachabilityRef, SCNetworkReachabilityFlags *);
static Boolean (*orig_private_reach_flags)(SCNetworkReachabilityRef, SCNetworkReachabilityFlags *);

static Boolean hook_reach_flags(SCNetworkReachabilityRef target, SCNetworkReachabilityFlags *flags) {
    if (tb_active() && flags) {
        *flags = kSCNetworkReachabilityFlagsReachable;
        return true;
    }
    return orig_reach_flags ? orig_reach_flags(target, flags) : false;
}

static Boolean hook_private_reach_flags(SCNetworkReachabilityRef target, SCNetworkReachabilityFlags *flags) {
    if (tb_active() && flags) {
        *flags = kSCNetworkReachabilityFlagsReachable;
        return true;
    }
    return orig_private_reach_flags ? orig_private_reach_flags(target, flags) : false;
}

static CFDictionaryRef (*orig_copy_proxies)(SCDynamicStoreRef);
static CFDictionaryRef hook_copy_proxies(SCDynamicStoreRef store) {
    if (tb_active()) {
        CFDictionaryRef d = tb_proxy_settings();
        if (d) return d;
    }
    return orig_copy_proxies ? orig_copy_proxies(store) : NULL;
}

static CFDictionaryRef (*orig_copy_proxies_options)(SCDynamicStoreRef, CFDictionaryRef);
static CFDictionaryRef hook_copy_proxies_options(SCDynamicStoreRef store, CFDictionaryRef options) {
    if (tb_active()) {
        CFDictionaryRef d = tb_proxy_settings();
        if (d) return d;
    }
    return orig_copy_proxies_options ? orig_copy_proxies_options(store, options) : NULL;
}

static CFDictionaryRef (*orig_cf_proxy_public)(void);
static CFDictionaryRef (*orig_cf_proxy_private)(void);
static CFDictionaryRef hook_cf_proxy_public(void) {
    if (tb_active()) {
        CFDictionaryRef d = tb_proxy_settings();
        if (d) return d;
    }
    return orig_cf_proxy_public ? orig_cf_proxy_public() : NULL;
}
static CFDictionaryRef hook_cf_proxy_private(void) {
    if (tb_active()) {
        CFDictionaryRef d = tb_proxy_settings();
        if (d) return d;
    }
    return orig_cf_proxy_private ? orig_cf_proxy_private() : NULL;
}

static CFArrayRef (*orig_cf_proxies_for_url)(CFURLRef, CFDictionaryRef);
static CFArrayRef hook_cf_proxies_for_url(CFURLRef url, CFDictionaryRef settings) {
    if (!url || !tb_active()) {
        return orig_cf_proxies_for_url ? orig_cf_proxies_for_url(url, settings) : NULL;
    }
    CFStringRef scheme = CFURLCopyScheme(url);
    if (!scheme) {
        return orig_cf_proxies_for_url ? orig_cf_proxies_for_url(url, settings) : NULL;
    }
    int isHTTP = CFStringCompare(scheme, CFSTR("http"), kCFCompareCaseInsensitive) == kCFCompareEqualTo;
    int isHTTPS = CFStringCompare(scheme, CFSTR("https"), kCFCompareCaseInsensitive) == kCFCompareEqualTo;
    if (!isHTTP && !isHTTPS) {
        CFRelease(scheme);
        return orig_cf_proxies_for_url ? orig_cf_proxies_for_url(url, settings) : NULL;
    }
    CFStringRef host = CFURLCopyHostName(url);
    if (host) {
        if (CFStringCompare(host, CFSTR("localhost"), kCFCompareCaseInsensitive) == kCFCompareEqualTo ||
            CFStringCompare(host, CFSTR("127.0.0.1"), kCFCompareCaseInsensitive) == kCFCompareEqualTo) {
            CFRelease(host);
            CFRelease(scheme);
            return orig_cf_proxies_for_url ? orig_cf_proxies_for_url(url, settings) : NULL;
        }
        CFRelease(host);
    }
    int port = g_proxyPort;
    CFNumberRef portNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &port);
    CFStringRef proxyHost = CFStringCreateWithCString(kCFAllocatorDefault, "127.0.0.1", kCFStringEncodingUTF8);
    CFStringRef type = isHTTPS ? kCFProxyTypeHTTPS : kCFProxyTypeHTTP;
    const void *keys[] = { kCFProxyTypeKey, kCFProxyHostNameKey, kCFProxyPortNumberKey };
    const void *vals[] = { type, proxyHost, portNum };
    CFDictionaryRef entry = CFDictionaryCreate(kCFAllocatorDefault, keys, vals, 3,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    const void *arrVal[] = { entry };
    CFArrayRef arr = CFArrayCreate(kCFAllocatorDefault, arrVal, 1, &kCFTypeArrayCallBacks);
    if (entry) CFRelease(entry);
    if (portNum) CFRelease(portNum);
    if (proxyHost) CFRelease(proxyHost);
    CFRelease(scheme);
    if (arr) return arr;
    return orig_cf_proxies_for_url ? orig_cf_proxies_for_url(url, settings) : NULL;
}

/* ------------------------------------------------------------------ */
/* Wi-Fi / CaptiveNetwork presentation                                  */
/* ------------------------------------------------------------------ */

typedef CFArrayRef (*CNCopySupportedInterfaces_t)(void);
typedef CFDictionaryRef (*CNCopyCurrentNetworkInfo_t)(CFStringRef);

static CNCopySupportedInterfaces_t orig_tb_supported = NULL;
static CNCopyCurrentNetworkInfo_t orig_tb_current = NULL;

/* iOS 9.3.6 exports these as __CNCopy* (two underscores). Keep the retries:
 * dlsym adds a leading underscore itself, so the plain name also fails. */
static void *tb_cn_symbol(void *handle, const char *name) {
    if (!handle || !name) return NULL;
    void *p = dlsym(handle, name);
    if (!p) {
        char buf[128];
        snprintf(buf, sizeof(buf), "_%s", name);
        p = dlsym(handle, buf);
    }
    if (!p) {
        char buf[128];
        snprintf(buf, sizeof(buf), "__%s", name);
        p = dlsym(handle, buf);
    }
    return p;
}

static CFArrayRef hook_tb_supported(void) {
    if (tb_active()) {
        const void *v = CFSTR("en0");
        return CFArrayCreate(kCFAllocatorDefault, &v, 1, &kCFTypeArrayCallBacks);
    }
    return orig_tb_supported ? orig_tb_supported() : NULL;
}

static CFDictionaryRef hook_tb_current(CFStringRef ifname) {
    if (tb_active() && ifname && CFStringCompare(ifname, CFSTR("en0"), 0) == kCFCompareEqualTo) {
        /* SSID is a string, but CaptiveNetwork clients read SSIDDATA as
         * CFData/NSData. Returning a CFString there crashes callers that use
         * bytes/CFDataGetBytePtr. */
        const UInt8 ssidBytes[] = "TetherBack";
        CFDataRef ssidData = CFDataCreate(kCFAllocatorDefault, ssidBytes, sizeof(ssidBytes) - 1);
        if (ssidData) {
            const void *keys[] = { CFSTR("SSID"), CFSTR("BSSID"), CFSTR("SSIDDATA") };
            const void *vals[] = { CFSTR("TetherBack"), CFSTR("00:11:22:33:44:55"), ssidData };
            CFDictionaryRef info = CFDictionaryCreate(kCFAllocatorDefault, keys, vals, 3,
                &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
            CFRelease(ssidData);
            return info;
        }
    }
    return orig_tb_current ? orig_tb_current(ifname) : NULL;
}

static IMP orig_wifi_enabled_legacy = NULL;
static IMP orig_wifi_enabled_modern = NULL;
static IMP orig_wifi_associated_legacy = NULL;
static IMP orig_wifi_associated_modern = NULL;
static IMP orig_wifi_powering_on = NULL;
static IMP orig_wifi_powering_off = NULL;
static IMP orig_wifi_powered = NULL;
static IMP orig_wifi_name_legacy = NULL;
static IMP orig_wifi_name_modern = NULL;
static IMP orig_wifi_bars_legacy = NULL;
static IMP orig_wifi_bars_modern = NULL;

/* A class may expose both an old and a new selector. Keep one original IMP
 * per selector; reusing one pointer makes the fallback call the wrong method
 * when TetherBack is inactive. */
static IMP tb_original_for(SEL cmd, const char *legacyName, IMP legacyImp,
                           const char *modernName, IMP modernImp) {
    if (sel_isEqual(cmd, sel_registerName(legacyName))) return legacyImp;
    if (modernName && sel_isEqual(cmd, sel_registerName(modernName))) return modernImp;
    return legacyImp ? legacyImp : modernImp;
}

static BOOL hook_wifi_enabled(id self, SEL _cmd) {
    if (tb_active()) return YES;
    IMP orig = tb_original_for(_cmd, "isWiFiEnabled", orig_wifi_enabled_legacy,
                               "wiFiEnabled", orig_wifi_enabled_modern);
    return orig ? ((BOOL (*)(id, SEL))orig)(self, _cmd) : NO;
}

static BOOL hook_wifi_associated(id self, SEL _cmd) {
    if (tb_active()) return YES;
    IMP orig = tb_original_for(_cmd, "isWiFiAssociated", orig_wifi_associated_legacy,
                               "isAssociated", orig_wifi_associated_modern);
    return orig ? ((BOOL (*)(id, SEL))orig)(self, _cmd) : NO;
}

static BOOL hook_wifi_powering(id self, SEL _cmd) {
    if (tb_active()) return NO;
    IMP orig = NULL;
    if (sel_isEqual(_cmd, sel_registerName("isPoweringOn"))) {
        orig = orig_wifi_powering_on;
    } else if (sel_isEqual(_cmd, sel_registerName("isPoweringOff"))) {
        orig = orig_wifi_powering_off;
    }
    return orig ? ((BOOL (*)(id, SEL))orig)(self, _cmd) : NO;
}

static BOOL hook_wifi_powered(id self, SEL _cmd) {
    if (tb_active()) return YES;
    return orig_wifi_powered ? ((BOOL (*)(id, SEL))orig_wifi_powered)(self, _cmd) : NO;
}

static id hook_wifi_name(id self, SEL _cmd) {
    if (tb_active()) return @"TetherBack";
    IMP orig = tb_original_for(_cmd, "networkName", orig_wifi_name_legacy,
                               "currentNetworkName", orig_wifi_name_modern);
    return orig ? ((id (*)(id, SEL))orig)(self, _cmd) : nil;
}

static int hook_wifi_bars(id self, SEL _cmd) {
    if (tb_active()) return 3;
    IMP orig = tb_original_for(_cmd, "wifiStrengthBars", orig_wifi_bars_legacy,
                               "signalStrengthBars", orig_wifi_bars_modern);
    return orig ? ((int (*)(id, SEL))orig)(self, _cmd) : 0;
}

static void tb_swizzle(Class cls, const char *name, IMP replacement, IMP *original) {
    if (!cls) return;
    Method m = class_getInstanceMethod(cls, sel_registerName(name));
    if (!m) return;
    IMP current = method_getImplementation(m);
    if (current == replacement) return;
    *original = current;
    method_setImplementation(m, replacement);
}

static void tb_wifi_hooks(void) {
    /* iOS 9 moved CaptiveNetwork to PrivateFrameworks. iOS 3 has no
     * CaptiveNetwork framework, so dlopen failure is expected there. */
    void *cn = dlopen("/System/Library/Frameworks/CaptiveNetwork.framework/CaptiveNetwork", RTLD_LAZY | RTLD_GLOBAL);
    if (!cn) {
        cn = dlopen("/System/Library/PrivateFrameworks/CaptiveNetwork.framework/CaptiveNetwork", RTLD_LAZY | RTLD_GLOBAL);
    }
    if (!cn) {
        cn = dlopen("/System/Library/SystemConfiguration/CaptiveNetworkSupport.bundle/CaptiveNetworkSupport", RTLD_LAZY | RTLD_GLOBAL);
    }
    orig_tb_supported = cn ? (CNCopySupportedInterfaces_t)tb_cn_symbol(cn, "CNCopySupportedInterfaces") : NULL;
    orig_tb_current = cn ? (CNCopyCurrentNetworkInfo_t)tb_cn_symbol(cn, "CNCopyCurrentNetworkInfo") : NULL;
    if (!orig_tb_supported) {
        orig_tb_supported = (CNCopySupportedInterfaces_t)tb_cn_symbol(RTLD_DEFAULT, "CNCopySupportedInterfaces");
    }
    if (!orig_tb_current) {
        orig_tb_current = (CNCopyCurrentNetworkInfo_t)tb_cn_symbol(RTLD_DEFAULT, "CNCopyCurrentNetworkInfo");
    }
    if (orig_tb_supported && g_MSHookFunction) {
        g_MSHookFunction((void *)orig_tb_supported, (void *)hook_tb_supported, (void **)&orig_tb_supported);
    }
    if (orig_tb_current && g_MSHookFunction) {
        g_MSHookFunction((void *)orig_tb_current, (void *)hook_tb_current, (void **)&orig_tb_current);
    }

    Class wifi = NSClassFromString(@"SBWiFiManager");
    if (wifi) {
        /* iPhone OS 3.x names. */
        tb_swizzle(wifi, "isWiFiEnabled", (IMP)hook_wifi_enabled, &orig_wifi_enabled_legacy);
        tb_swizzle(wifi, "isWiFiAssociated", (IMP)hook_wifi_associated, &orig_wifi_associated_legacy);
        tb_swizzle(wifi, "isPoweringOn", (IMP)hook_wifi_powering, &orig_wifi_powering_on);
        tb_swizzle(wifi, "isPoweringOff", (IMP)hook_wifi_powering, &orig_wifi_powering_off);
        tb_swizzle(wifi, "networkName", (IMP)hook_wifi_name, &orig_wifi_name_legacy);
        tb_swizzle(wifi, "wifiStrengthBars", (IMP)hook_wifi_bars, &orig_wifi_bars_legacy);
        /* iOS 7-9 names (verified against 9.3.6 SpringBoard). */
        tb_swizzle(wifi, "wiFiEnabled", (IMP)hook_wifi_enabled, &orig_wifi_enabled_modern);
        tb_swizzle(wifi, "isAssociated", (IMP)hook_wifi_associated, &orig_wifi_associated_modern);
        tb_swizzle(wifi, "isPowered", (IMP)hook_wifi_powered, &orig_wifi_powered);
        tb_swizzle(wifi, "currentNetworkName", (IMP)hook_wifi_name, &orig_wifi_name_modern);
        tb_swizzle(wifi, "signalStrengthBars", (IMP)hook_wifi_bars, &orig_wifi_bars_modern);
    }
}

/* ------------------------------------------------------------------ */
/* SpringBoard action bridge                                            */
/* ------------------------------------------------------------------ */

@interface TetherBackActions : NSObject {
    unsigned long long _lastSeq;
}
- (void)poll;
- (void)perform:(NSDictionary *)action;
@end

@implementation TetherBackActions

- (id)init {
    self = [super init];
    if (self) {
        _lastSeq = 0;
        [NSThread detachNewThreadSelector:@selector(poll) toTarget:self withObject:nil];
    }
    return self;
}

- (void)poll {
    while (1) {
        NSAutoreleasePool *pool = [[NSAutoreleasePool alloc] init];
        NSString *text = [NSString stringWithContentsOfFile:[NSString stringWithUTF8String:g_actionPath]
                                                   encoding:NSUTF8StringEncoding
                                                      error:NULL];
        if (text) {
            NSRange nl1 = [text rangeOfString:@"\n"];
            if (nl1.location != NSNotFound) {
                NSString *head = [text substringToIndex:nl1.location];
                if ([head hasPrefix:@"SEQ "]) {
                    unsigned long long seq = strtoull([[head substringFromIndex:4] UTF8String], NULL, 10);
                    if (seq > _lastSeq) {
                        _lastSeq = seq;
                        NSRange rest = NSMakeRange(nl1.location + 1, [text length] - nl1.location - 1);
                        NSRange nl2 = [text rangeOfString:@"\n" options:0 range:rest];
                        if (nl2.location != NSNotFound) {
                            NSString *kind = [text substringWithRange:NSMakeRange(rest.location, nl2.location - rest.location)];
                            NSString *value = [text substringFromIndex:nl2.location + 1];
                            NSDictionary *action = [NSDictionary dictionaryWithObjectsAndKeys:
                                kind, @"kind", value, @"value", nil];
                            [self performSelectorOnMainThread:@selector(perform:) withObject:action waitUntilDone:NO];
                        }
                    }
                }
            }
        }
        [pool drain];
        [NSThread sleepForTimeInterval:0.4];
    }
}

- (void)perform:(NSDictionary *)action {
    NSString *kind = [action objectForKey:@"kind"];
    NSString *value = [action objectForKey:@"value"];
    if ([kind isEqualToString:@"CLIPBOARD"]) {
        tblog(@"setting clipboard (%lu chars)", (unsigned long)[value length]);
        Class pasteboardClass = NSClassFromString(@"UIPasteboard");
        if (pasteboardClass) {
            id pasteboard = [pasteboardClass performSelector:sel_registerName("generalPasteboard")];
            if (pasteboard) {
                [pasteboard performSelector:sel_registerName("setString:") withObject:value];
            }
        }
    }
}
@end

/* ------------------------------------------------------------------ */
/* Init                                                                */
/* ------------------------------------------------------------------ */

static int g_hooks_installed = 0;

static int tb_find_mshook(void) {
    if (g_MSHookFunction) return 1;
    g_MSHookFunction = (MSHookFunction_t)dlsym(RTLD_DEFAULT, "MSHookFunction");
    if (!g_MSHookFunction) {
        void *sub = dlopen("/usr/lib/libsubstrate.dylib", RTLD_LAZY | RTLD_GLOBAL);
        if (!sub) sub = dlopen("/usr/lib/libsubstrate.0.dylib", RTLD_LAZY | RTLD_GLOBAL);
        if (!sub) sub = dlopen("/usr/lib/libsubstitute.dylib", RTLD_LAZY | RTLD_GLOBAL);
        if (!sub) sub = dlopen("/usr/lib/libsubstitute.0.dylib", RTLD_LAZY | RTLD_GLOBAL);
        if (!sub) sub = dlopen("/Library/Frameworks/CydiaSubstrate.framework/CydiaSubstrate", RTLD_LAZY | RTLD_GLOBAL);
        if (sub) g_MSHookFunction = (MSHookFunction_t)dlsym(sub, "MSHookFunction");
    }
    return g_MSHookFunction != NULL;
}

static void tb_install_hooks(void) {
    if (g_hooks_installed || !g_MSHookFunction) return;
    g_hooks_installed = 1;

    void *reach = dlsym(RTLD_DEFAULT, "SCNetworkReachabilityGetFlags");
    if (reach) {
        g_MSHookFunction(reach, (void *)hook_reach_flags, (void **)&orig_reach_flags);
    } else {
        tblog(@"SCNetworkReachabilityGetFlags not found");
    }
    void *privReach = NULL;
    if (tb_private_offsets_ok()) {
        void *scImage = tb_image_base("SystemConfiguration.framework/SystemConfiguration");
        if (scImage) {
            privReach = (void *)((uintptr_t)scImage + TB_SC_PRIVATE_OFFSET);
        }
    }
    if (!privReach) {
        privReach = dlsym(RTLD_DEFAULT, "__SCNetworkReachabilityGetFlags");
    }
    if (privReach) {
        g_MSHookFunction(privReach, (void *)hook_private_reach_flags, (void **)&orig_private_reach_flags);
    }

    void *copyProxies = dlsym(RTLD_DEFAULT, "SCDynamicStoreCopyProxies");
    if (copyProxies) {
        g_MSHookFunction(copyProxies, (void *)hook_copy_proxies, (void **)&orig_copy_proxies);
    }
    void *copyProxiesOptions = dlsym(RTLD_DEFAULT, "SCDynamicStoreCopyProxiesWithOptions");
    if (copyProxiesOptions) {
        g_MSHookFunction(copyProxiesOptions, (void *)hook_copy_proxies_options, (void **)&orig_copy_proxies_options);
    }
    void *cfSettings = dlsym(RTLD_DEFAULT, "CFNetworkCopySystemProxySettings");
    if (cfSettings) {
        g_MSHookFunction(cfSettings, (void *)hook_cf_proxy_public, (void **)&orig_cf_proxy_public);
    }
    void *cfPrivate = NULL;
    if (tb_private_offsets_ok()) {
        void *cfImage = tb_image_base("CFNetwork.framework/CFNetwork");
        if (cfImage) {
            /* Thumb function: bit 0 of the call address is set. */
            cfPrivate = (void *)((uintptr_t)cfImage + TB_CF_PRIVATE_OFFSET + 1);
        }
    }
    if (!cfPrivate) {
        cfPrivate = dlsym(RTLD_DEFAULT, "__CFNetworkCopySystemProxySettings");
    }
    if (cfPrivate) {
        g_MSHookFunction(cfPrivate, (void *)hook_cf_proxy_private, (void **)&orig_cf_proxy_private);
    } else {
        tblog(@"private CFNetwork proxy symbol unavailable");
    }
    void *cfForURL = dlsym(RTLD_DEFAULT, "CFNetworkCopyProxiesForURL");
    if (cfForURL) {
        g_MSHookFunction(cfForURL, (void *)hook_cf_proxies_for_url, (void **)&orig_cf_proxies_for_url);
    } else {
        tblog(@"CFNetworkCopyProxiesForURL not found");
    }
    tb_wifi_hooks();
    tblog(@"hooks installed");
}

static void *tb_bootstrap_thread(void *arg) {
    (void)arg;
    for (int i = 0; i < 150; i++) {
        if (!g_hooks_installed && tb_find_mshook()) {
            tb_install_hooks();
            return NULL;
        }
        usleep(100000);
    }
    tblog(@"MSHookFunction still unavailable; tweak inactive");
    return NULL;
}

__attribute__((constructor))
static void TetherBackInit(void) {
    NSAutoreleasePool *pool = [[NSAutoreleasePool alloc] init];
    snprintf(g_activePath, sizeof(g_activePath), "%s/active", kStateDir);
    snprintf(g_actionPath, sizeof(g_actionPath), "%s/action", kStateDir);
    snprintf(g_logPath, sizeof(g_logPath), "%s/tweak.log", kStateDir);

    if (notify_register_check(TB_NOTIFY_ACTIVE, &g_notifyToken) != 0) {
        g_notifyToken = -1;
    }

    tb_read_prefs();
    NSString *bundle = [[NSBundle mainBundle] bundleIdentifier];
    if ([bundle isEqualToString:@"com.apple.springboard"]) {
        [[[TetherBackActions alloc] init] autorelease];
    }
    if (tb_find_mshook()) {
        tb_install_hooks();
    } else {
        /* Substrate may finish initializing after this constructor on very old
         * iOS releases. Retry briefly on a background thread. */
        pthread_t t;
        if (pthread_create(&t, NULL, tb_bootstrap_thread, NULL) == 0) {
            pthread_detach(t);
        }
    }
    tblog(@"loaded in %@ (port %d, enabled=%d, hookfn=%d)", bundle, g_proxyPort, g_enabled, g_MSHookFunction != NULL);
    [pool drain];
}
