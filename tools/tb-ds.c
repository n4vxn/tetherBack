/* cn-ds: test configd dynamic-store removal APIs on 3.1.3. */
#include <SystemConfiguration/SystemConfiguration.h>
#include <dlfcn.h>
#include <stdio.h>
#include <string.h>

typedef SCDynamicStoreRef (*CreateFn)(CFAllocatorRef, CFStringRef, SCDynamicStoreCallBack, SCDynamicStoreContext *);
typedef Boolean (*SetFn)(SCDynamicStoreRef, CFStringRef, CFPropertyListRef);
typedef Boolean (*RemoveFn)(SCDynamicStoreRef, CFStringRef);
typedef Boolean (*MultipleFn)(SCDynamicStoreRef, CFDictionaryRef, CFArrayRef, CFArrayRef);

int main(void) {
    void *h = dlopen("/System/Library/Frameworks/SystemConfiguration.framework/SystemConfiguration", RTLD_LAZY);
    printf("dlopen=%p\n", h);
    CreateFn create = (CreateFn)dlsym(h, "SCDynamicStoreCreate");
    SetFn set = (SetFn)dlsym(h, "SCDynamicStoreSetValue");
    RemoveFn rem = (RemoveFn)dlsym(h, "SCDynamicStoreRemoveValue");
    MultipleFn multi = (MultipleFn)dlsym(h, "SCDynamicStoreSetMultiple");
    printf("create=%p set=%p remove=%p multiple=%p\n", create, set, rem, multi);
    SCDynamicStoreRef s = create(kCFAllocatorDefault, CFSTR("cntest"), NULL, NULL);
    printf("store=%p\n", s);
    CFStringRef key = CFSTR("State:/Network/Service/TetherBack/IPv4");
    if (set) printf("set-null=%d\n", set(s, key, NULL));
    if (rem) printf("remove=%d\n", rem(s, key));
    if (multi) {
        const void *v[] = { key };
        CFArrayRef a = CFArrayCreate(kCFAllocatorDefault, v, 1, &kCFTypeArrayCallBacks);
        printf("multi-remove=%d\n", multi(s, NULL, a, NULL));
        CFRelease(a);
    }
    return 0;
}
