/*
 * TetherBackSystemProxy.c
 *
 * Publishes a complete configd network state while the USB tunnel is up:
 *   - State:/Network/Global/IPv4      (primary service -> lo0)
 *   - State:/Network/Global/DNS
 *   - State:/Network/Global/Proxies   (127.0.0.1:8080)
 *   - State:/Network/Service/TetherBack/IPv4
 *   - State:/Network/Service/TetherBack/Interface
 *   - State:/Network/Service/TetherBack/DNS
 *   - State:/Network/Interface/lo0/IPv4
 *   - State:/Network/Interface/lo0/Link
 *
 * CFNetwork's proxy lookup and SCNetworkReachability both consume these keys,
 * so apps see an online network without any C function hooks. The original
 * values are snapshotted and restored on disconnect/uninstall.
 */

#include <CoreFoundation/CoreFoundation.h>
#include <SystemConfiguration/SystemConfiguration.h>
#include <dlfcn.h>
#include <notify.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "TetherBackSystemProxy.h"

typedef SCDynamicStoreRef (*CNStoreCreate)(CFAllocatorRef, CFStringRef, SCDynamicStoreCallBack, SCDynamicStoreContext *);
typedef CFPropertyListRef (*CNStoreCopy)(SCDynamicStoreRef, CFStringRef);
typedef Boolean (*CNStoreSet)(SCDynamicStoreRef, CFStringRef, CFPropertyListRef);
typedef Boolean (*CNStoreRemove)(SCDynamicStoreRef, CFStringRef);
typedef Boolean (*CNStoreSetMultiple)(SCDynamicStoreRef, CFDictionaryRef, CFArrayRef, CFArrayRef);

static CNStoreCreate p_store_create = NULL;
static CNStoreCopy p_store_copy = NULL;
static CNStoreSet p_store_set = NULL;
static CNStoreRemove p_store_remove = NULL;
static CNStoreSetMultiple p_store_set_multiple = NULL;

static int remove_value(SCDynamicStoreRef store, CFStringRef key);

static int g_published_port = 8080;

#define TB_SERVICE "TetherBack"

static int resolve_store_symbols(void) {
    if (p_store_create && p_store_copy && p_store_set) return 0;
    p_store_create = (CNStoreCreate)dlsym(RTLD_DEFAULT, "SCDynamicStoreCreate");
    p_store_copy = (CNStoreCopy)dlsym(RTLD_DEFAULT, "SCDynamicStoreCopyValue");
    p_store_set = (CNStoreSet)dlsym(RTLD_DEFAULT, "SCDynamicStoreSetValue");
    p_store_remove = (CNStoreRemove)dlsym(RTLD_DEFAULT, "SCDynamicStoreRemoveValue");
    p_store_set_multiple = (CNStoreSetMultiple)dlsym(RTLD_DEFAULT, "SCDynamicStoreSetMultiple");
    return (p_store_create && p_store_copy && p_store_set) ? 0 : -1;
}

static SCDynamicStoreRef open_store(void) {
    if (resolve_store_symbols() != 0) return NULL;
    return p_store_create(kCFAllocatorDefault, CFSTR("TetherBack"), NULL, NULL);
}

static char *path_join(const char *dir, const char *name) {
    size_t n = strlen(dir) + strlen(name) + 2;
    char *p = (char *)malloc(n);
    if (!p) return NULL;
    snprintf(p, n, "%s/%s", dir, name);
    return p;
}

static int file_exists(const char *p) {
    struct stat st;
    return stat(p, &st) == 0;
}

static int write_text_file(const char *path, const char *text) {
    FILE *f = fopen(path, "w");
    if (!f) return -1;
    fputs(text, f);
    fclose(f);
    return 0;
}

static int save_plist(CFPropertyListRef plist, const char *path) {
    CFURLRef url = CFURLCreateFromFileSystemRepresentation(
        kCFAllocatorDefault, (const UInt8 *)path, (CFIndex)strlen(path), false);
    if (!url) return -1;
    CFWriteStreamRef ws = CFWriteStreamCreateWithFile(kCFAllocatorDefault, url);
    CFRelease(url);
    if (!ws) return -1;
    int ok = -1;
    if (CFWriteStreamOpen(ws)) {
        if (CFPropertyListWriteToStream(plist, ws, kCFPropertyListXMLFormat_v1_0, NULL) > 0) {
            ok = 0;
        }
        CFWriteStreamClose(ws);
    }
    CFRelease(ws);
    return ok;
}

static CFPropertyListRef load_plist(const char *path) {
    FILE *f = fopen(path, "rb");
    if (!f) return NULL;
    fseek(f, 0, SEEK_END);
    long n = ftell(f);
    fseek(f, 0, SEEK_SET);
    if (n <= 0 || n > (4 << 20)) {
        fclose(f);
        return NULL;
    }
    UInt8 *buf = (UInt8 *)malloc((size_t)n);
    if (!buf) {
        fclose(f);
        return NULL;
    }
    size_t got = fread(buf, 1, (size_t)n, f);
    fclose(f);
    if (got != (size_t)n) {
        free(buf);
        return NULL;
    }
    CFDataRef data = CFDataCreateWithBytesNoCopy(kCFAllocatorDefault, buf, (CFIndex)n, kCFAllocatorMalloc);
    if (!data) {
        free(buf);
        return NULL;
    }
    CFPropertyListRef plist = CFPropertyListCreateFromXMLData(
        kCFAllocatorDefault, data, kCFPropertyListImmutable, NULL);
    CFRelease(data);
    return plist;
}

static CFStringRef key_global_ipv4(void) { return CFSTR("State:/Network/Global/IPv4"); }
static CFStringRef key_global_dns(void)  { return CFSTR("State:/Network/Global/DNS"); }
static CFStringRef key_global_proxies(void) { return CFSTR("State:/Network/Global/Proxies"); }
static CFStringRef key_service_ipv4(void) { return CFSTR("State:/Network/Service/" TB_SERVICE "/IPv4"); }
static CFStringRef key_service_if(void)   { return CFSTR("State:/Network/Service/" TB_SERVICE "/Interface"); }
static CFStringRef key_service_dns(void)  { return CFSTR("State:/Network/Service/" TB_SERVICE "/DNS"); }
static CFStringRef key_service_proxies(void) { return CFSTR("State:/Network/Service/" TB_SERVICE "/Proxies"); }
static CFStringRef key_lo0_ipv4(void)     { return CFSTR("State:/Network/Interface/lo0/IPv4"); }
static CFStringRef key_lo0_link(void)     { return CFSTR("State:/Network/Interface/lo0/Link"); }

static CFArrayRef managed_keys(void) {
    static const void *keys[9];
    keys[0] = (const void *)key_global_ipv4();
    keys[1] = (const void *)key_global_dns();
    keys[2] = (const void *)key_global_proxies();
    keys[3] = (const void *)key_service_ipv4();
    keys[4] = (const void *)key_service_if();
    keys[5] = (const void *)key_service_dns();
    keys[6] = (const void *)key_lo0_ipv4();
    keys[7] = (const void *)key_lo0_link();
    keys[8] = (const void *)key_service_proxies();
    return CFArrayCreate(kCFAllocatorDefault, keys, 9, &kCFTypeArrayCallBacks);
}

static CFMutableArrayRef str_array(const char *a, const char *b) {
    CFMutableArrayRef arr = CFArrayCreateMutable(kCFAllocatorDefault, 0, &kCFTypeArrayCallBacks);
    if (!arr) return NULL;
    if (a) {
        CFStringRef s = CFStringCreateWithCString(kCFAllocatorDefault, a, kCFStringEncodingUTF8);
        if (s) { CFArrayAppendValue(arr, s); CFRelease(s); }
    }
    if (b) {
        CFStringRef s = CFStringCreateWithCString(kCFAllocatorDefault, b, kCFStringEncodingUTF8);
        if (s) { CFArrayAppendValue(arr, s); CFRelease(s); }
    }
    return arr;
}

static CFMutableDictionaryRef dict_with_strings(const char **keys, const char **vals, int n) {
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    for (int i = 0; i < n; i++) {
        CFStringRef k = CFStringCreateWithCString(kCFAllocatorDefault, keys[i], kCFStringEncodingUTF8);
        CFStringRef v = CFStringCreateWithCString(kCFAllocatorDefault, vals[i], kCFStringEncodingUTF8);
        if (k && v) CFDictionarySetValue(d, k, v);
        if (k) CFRelease(k);
        if (v) CFRelease(v);
    }
    return d;
}

static CFMutableDictionaryRef build_global_ipv4(void) {
    const char *k[] = {"PrimaryInterface", "PrimaryService", "Router", "PrimaryIPv4Identifier"};
    const char *v[] = {"lo0", TB_SERVICE, "127.0.0.1", TB_SERVICE};
    return dict_with_strings(k, v, 4);
}

static CFMutableDictionaryRef build_global_dns(void) {
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    CFMutableArrayRef addrs = str_array("127.0.0.1", NULL);
    CFMutableArrayRef search = CFArrayCreateMutable(kCFAllocatorDefault, 0, &kCFTypeArrayCallBacks);
    if (addrs) { CFDictionarySetValue(d, CFSTR("ServerAddresses"), addrs); CFRelease(addrs); }
    if (search) { CFDictionarySetValue(d, CFSTR("SearchDomains"), search); CFRelease(search); }
    return d;
}

static CFMutableDictionaryRef build_proxies(int port) {
    int one = 1, zero = 0;
    CFNumberRef n1 = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &one);
    CFNumberRef n0 = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &zero);
    CFNumberRef p = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &port);
    CFStringRef host = CFStringCreateWithCString(kCFAllocatorDefault, "127.0.0.1", kCFStringEncodingUTF8);
    CFMutableArrayRef ex = CFArrayCreateMutable(kCFAllocatorDefault, 0, &kCFTypeArrayCallBacks);
    CFArrayAppendValue(ex, CFSTR("localhost"));
    CFArrayAppendValue(ex, CFSTR("127.0.0.1"));
    CFArrayAppendValue(ex, CFSTR("::1"));
    CFArrayAppendValue(ex, CFSTR("*.local"));

    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    CFDictionarySetValue(d, CFSTR("HTTPEnable"), n1);
    CFDictionarySetValue(d, CFSTR("HTTPProxy"), host);
    CFDictionarySetValue(d, CFSTR("HTTPPort"), p);
    CFDictionarySetValue(d, CFSTR("HTTPSEnable"), n1);
    CFDictionarySetValue(d, CFSTR("HTTPSProxy"), host);
    CFDictionarySetValue(d, CFSTR("HTTPSPort"), p);
    CFDictionarySetValue(d, CFSTR("SOCKSEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ProxyAutoConfigEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ProxyAutoDiscoveryEnable"), n0);
    CFDictionarySetValue(d, CFSTR("ExcludeSimpleHostnames"), n0);
    CFDictionarySetValue(d, CFSTR("ExceptionsList"), ex);

    CFRelease(n1);
    CFRelease(n0);
    CFRelease(p);
    CFRelease(host);
    CFRelease(ex);
    return d;
}

static CFMutableDictionaryRef build_service_ipv4(void) {
    const char *k[] = {"Router", "InterfaceName", "NetworkSignature"};
    const char *v[] = {"127.0.0.1", "lo0", TB_SERVICE};
    CFMutableDictionaryRef d = dict_with_strings(k, v, 3);
    CFMutableArrayRef addrs = str_array("127.0.0.1", NULL);
    CFMutableArrayRef masks = str_array("255.0.0.0", NULL);
    if (addrs) { CFDictionarySetValue(d, CFSTR("Addresses"), addrs); CFRelease(addrs); }
    if (masks) { CFDictionarySetValue(d, CFSTR("SubnetMasks"), masks); CFRelease(masks); }
    return d;
}

static CFMutableDictionaryRef build_service_interface(void) {
    const char *k[] = {"DeviceName", "Hardware", "Type", "SubType"};
    const char *v[] = {"lo0", "Loopback", "Loopback", "Loopback"};
    return dict_with_strings(k, v, 4);
}

static CFMutableDictionaryRef build_lo0_ipv4(void) {
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    CFMutableArrayRef addrs = str_array("127.0.0.1", NULL);
    CFMutableArrayRef masks = str_array("255.0.0.0", NULL);
    CFMutableArrayRef bcast = str_array("127.0.0.1", NULL);
    if (addrs) { CFDictionarySetValue(d, CFSTR("Addresses"), addrs); CFRelease(addrs); }
    if (masks) { CFDictionarySetValue(d, CFSTR("SubnetMasks"), masks); CFRelease(masks); }
    if (bcast) { CFDictionarySetValue(d, CFSTR("BroadcastAddresses"), bcast); CFRelease(bcast); }
    return d;
}

static CFMutableDictionaryRef build_lo0_link(void) {
    int one = 1;
    CFNumberRef n1 = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &one);
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return NULL;
    CFDictionarySetValue(d, CFSTR("Active"), n1);
    CFStringRef name = CFStringCreateWithCString(kCFAllocatorDefault, "lo0", kCFStringEncodingUTF8);
    if (name) { CFDictionarySetValue(d, CFSTR("InterfaceName"), name); CFRelease(name); }
    CFRelease(n1);
    return d;
}

static int dict_string_equals(CFDictionaryRef d, CFStringRef key, const char *value) {
    if (!d || CFGetTypeID(d) != CFDictionaryGetTypeID()) return 0;
    CFStringRef v = (CFStringRef)CFDictionaryGetValue(d, key);
    if (!v || CFGetTypeID(v) != CFStringGetTypeID()) return 0;
    CFStringRef want = CFStringCreateWithCString(kCFAllocatorDefault, value, kCFStringEncodingUTF8);
    int eq = want && CFStringCompare(v, want, 0) == kCFCompareEqualTo;
    if (want) CFRelease(want);
    return eq;
}

static int dict_int_equals(CFDictionaryRef d, CFStringRef key, int value) {
    if (!d || CFGetTypeID(d) != CFDictionaryGetTypeID()) return 0;
    CFNumberRef v = (CFNumberRef)CFDictionaryGetValue(d, key);
    if (!v || CFGetTypeID(v) != CFNumberGetTypeID()) return 0;
    int x = 0;
    CFNumberGetValue(v, kCFNumberIntType, &x);
    return x == value;
}

static int our_global_ipv4(CFPropertyListRef v) {
    CFDictionaryRef d = (CFDictionaryRef)v;
    return dict_string_equals(d, CFSTR("PrimaryService"), TB_SERVICE) ||
           (dict_string_equals(d, CFSTR("PrimaryInterface"), "lo0") &&
            dict_string_equals(d, CFSTR("Router"), "127.0.0.1"));
}

static int our_proxies(CFPropertyListRef v) {
    CFDictionaryRef d = (CFDictionaryRef)v;
    return dict_string_equals(d, CFSTR("HTTPProxy"), "127.0.0.1") &&
           dict_int_equals(d, CFSTR("HTTPPort"), g_published_port);
}

static int our_dns(CFPropertyListRef v) {
    if (!v || CFGetTypeID(v) != CFDictionaryGetTypeID()) return 0;
    CFArrayRef a = (CFArrayRef)CFDictionaryGetValue((CFDictionaryRef)v, CFSTR("ServerAddresses"));
    if (!a || CFGetTypeID(a) != CFArrayGetTypeID() || CFArrayGetCount(a) != 1) return 0;
    CFStringRef s = (CFStringRef)CFArrayGetValueAtIndex(a, 0);
    return s && CFGetTypeID(s) == CFStringGetTypeID() &&
           CFStringCompare(s, CFSTR("127.0.0.1"), 0) == kCFCompareEqualTo;
}

static int value_is_ours(CFStringRef key, CFPropertyListRef v) {
    if (key == key_service_ipv4() || key == key_service_if() || key == key_service_dns() || key == key_service_proxies()) return 1;
    if (key == key_lo0_link()) return 1;
    if (key == key_global_ipv4()) return our_global_ipv4(v);
    if (key == key_global_proxies()) return our_proxies(v);
    if (key == key_global_dns()) return our_dns(v);
    return 0;
}

static void set_empty_dict(SCDynamicStoreRef store, CFStringRef key) {
    CFMutableDictionaryRef d = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!d) return;
    p_store_set(store, key, d);
    CFRelease(d);
}

/* Remove our keys without leaving a circular Global/IPv4 -> Service/TetherBack
 * reference that makes configd immediately recreate the service entity. */
static void cleanup_ours(SCDynamicStoreRef store) {
    CFPropertyListRef v = p_store_copy(store, key_global_ipv4());
    int global_ours = v && our_global_ipv4(v);
    if (global_ours) set_empty_dict(store, key_global_ipv4());
    if (v) CFRelease(v);

    remove_value(store, key_service_ipv4());
    remove_value(store, key_service_if());
    remove_value(store, key_service_dns());
    remove_value(store, key_service_proxies());
    remove_value(store, key_lo0_link());

    if (global_ours) {
        remove_value(store, key_global_ipv4());
    }
    v = p_store_copy(store, key_global_proxies());
    if (v) {
        if (our_proxies(v)) remove_value(store, key_global_proxies());
        CFRelease(v);
    }
    v = p_store_copy(store, key_global_dns());
    if (v) {
        if (our_dns(v)) remove_value(store, key_global_dns());
        CFRelease(v);
    }
}

static void snapshot_keys(SCDynamicStoreRef store, const char *state_dir) {
    char *snap = path_join(state_dir, "dynamicstore.orig.plist");
    if (!snap) return;
    if (file_exists(snap)) {
        free(snap);
        return;
    }
    CFMutableDictionaryRef present = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFMutableArrayRef absent = CFArrayCreateMutable(kCFAllocatorDefault, 0, &kCFTypeArrayCallBacks);
    CFArrayRef keys = managed_keys();
    CFIndex n = CFArrayGetCount(keys);
    for (CFIndex i = 0; i < n; i++) {
        CFStringRef key = (CFStringRef)CFArrayGetValueAtIndex(keys, i);
        CFPropertyListRef v = p_store_copy(store, key);
        if (v && !value_is_ours(key, v)) {
            CFDictionarySetValue(present, key, v);
            CFRelease(v);
        } else {
            if (v) CFRelease(v);
            CFArrayAppendValue(absent, key);
        }
    }
    CFMutableDictionaryRef wrap = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFDictionarySetValue(wrap, CFSTR("present"), present);
    CFDictionarySetValue(wrap, CFSTR("absent"), absent);
    save_plist(wrap, snap);
    CFRelease(wrap);
    CFRelease(present);
    CFRelease(absent);
    CFRelease(keys);
    free(snap);
}

static int apply_value(SCDynamicStoreRef store, CFStringRef key, CFPropertyListRef value) {
    return p_store_set(store, key, value) ? 0 : -1;
}

static int apply_owned(SCDynamicStoreRef store, CFStringRef key, CFPropertyListRef value) {
    int rc = apply_value(store, key, value);
    if (value) CFRelease(value);
    return rc;
}

static int remove_value(SCDynamicStoreRef store, CFStringRef key) {
    if (p_store_set_multiple) {
        const void *vals[] = { key };
        CFArrayRef arr = CFArrayCreate(kCFAllocatorDefault, vals, 1, &kCFTypeArrayCallBacks);
        if (!arr) return -1;
        int rc = p_store_set_multiple(store, NULL, arr, NULL) ? 0 : -1;
        CFRelease(arr);
        if (rc == 0) return 0;
    }
    if (p_store_remove) return p_store_remove(store, key) ? 0 : -1;
    return -1;
}

int tb_system_proxy_restore(const char *state_dir) {
    char *snap = path_join(state_dir, "dynamicstore.orig.plist");
    char *active = path_join(state_dir, "dynamicstore.active");
    int rc = 0;
    if (!snap || !active) goto out;
    if (!file_exists(active)) {
        /* Remove any of our service keys that might have survived a crash. */
        SCDynamicStoreRef store = open_store();
        if (store) {
            cleanup_ours(store);
            CFRelease(store);
        }
        rc = 0;
        goto out;
    }
    SCDynamicStoreRef store = open_store();
    if (!store) { rc = -1; goto out; }
    CFPropertyListRef wrap = load_plist(snap);
    CFDictionaryRef present = NULL;
    if (wrap && CFGetTypeID(wrap) == CFDictionaryGetTypeID()) {
        present = (CFDictionaryRef)CFDictionaryGetValue((CFDictionaryRef)wrap, CFSTR("present"));
        if (present && CFGetTypeID(present) != CFDictionaryGetTypeID()) present = NULL;
    }

    CFPropertyListRef origGlobal = present ? CFDictionaryGetValue(present, key_global_ipv4()) : NULL;
    int globalWasPresent = origGlobal != NULL;
    if (globalWasPresent) {
        if (apply_value(store, key_global_ipv4(), origGlobal) != 0) rc = -1;
    } else {
        /* Break the Global/IPv4 -> Service/TetherBack reference first. */
        set_empty_dict(store, key_global_ipv4());
    }

    remove_value(store, key_service_ipv4());
    remove_value(store, key_service_if());
    remove_value(store, key_service_dns());
    remove_value(store, key_service_proxies());
    remove_value(store, key_lo0_link());

    CFStringRef simpleKeys[] = { key_global_dns(), key_global_proxies(), key_lo0_ipv4(), key_lo0_link() };
    for (int i = 0; i < 4; i++) {
        CFStringRef k = simpleKeys[i];
        CFPropertyListRef v = present ? CFDictionaryGetValue(present, k) : NULL;
        if (v) {
            if (apply_value(store, k, v) != 0) rc = -1;
        } else {
            remove_value(store, k);
        }
    }

    if (!globalWasPresent) {
        remove_value(store, key_global_ipv4());
    }
    if (wrap) CFRelease(wrap);
    /* Always remove any remaining TetherBack-owned keys. */
    cleanup_ours(store);
    notify_post("com.apple.system.config.network_change");
    CFRelease(store);
    unlink(snap);
    unlink(active);
out:
    free(snap);
    free(active);
    return rc;
}

int tb_system_proxy_enable(int port, const char *state_dir) {
    char *snap = path_join(state_dir, "dynamicstore.orig.plist");
    char *active = path_join(state_dir, "dynamicstore.active");
    int rc = -1;
    if (!snap || !active) goto out;
    SCDynamicStoreRef store = open_store();
    if (!store) goto out;

    g_published_port = port;
    snapshot_keys(store, state_dir);

    if (apply_owned(store, key_global_ipv4(), build_global_ipv4()) != 0) goto fail;
    if (apply_owned(store, key_global_dns(), build_global_dns()) != 0) goto fail;
    if (apply_owned(store, key_global_proxies(), build_proxies(port)) != 0) goto fail;
    if (apply_owned(store, key_service_ipv4(), build_service_ipv4()) != 0) goto fail;
    if (apply_owned(store, key_service_if(), build_service_interface()) != 0) goto fail;
    if (apply_owned(store, key_service_dns(), build_global_dns()) != 0) goto fail;
    if (apply_owned(store, key_service_proxies(), build_proxies(port)) != 0) goto fail;
    if (apply_owned(store, key_lo0_ipv4(), build_lo0_ipv4()) != 0) goto fail;
    if (apply_owned(store, key_lo0_link(), build_lo0_link()) != 0) goto fail;

    write_text_file(active, "active\n");
    notify_post("com.apple.system.config.network_change");
    rc = 0;
fail:
    CFRelease(store);
out:
    free(snap);
    free(active);
    return rc;
}
