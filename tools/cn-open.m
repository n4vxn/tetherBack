/* cn-open: ask SpringBoard to open a URL (diagnostic helper). */
#import <Foundation/Foundation.h>
#include <dlfcn.h>

typedef int (*SBSLaunchURLFn)(CFURLRef);
typedef int (*SBSLaunchIDFn)(CFStringRef, Boolean);

int main(int argc, char **argv) {
    NSAutoreleasePool *pool = [[NSAutoreleasePool alloc] init];
    if (argc < 2) return 2;
    void *h = dlopen("/System/Library/PrivateFrameworks/SpringBoardServices.framework/SpringBoardServices", RTLD_LAZY | RTLD_GLOBAL);
    if (!h) {
        printf("dlopen failed: %s\n", dlerror());
        [pool drain];
        return 1;
    }
    SBSLaunchURLFn openURL = (SBSLaunchURLFn)dlsym(h, "SBSOpenSensitiveURL");
    if (!openURL) openURL = (SBSLaunchURLFn)dlsym(h, "SBSLaunchApplicationForURL");
    if (!openURL) openURL = (SBSLaunchURLFn)dlsym(h, "SBSOpenURL");
    if (openURL) {
        NSURL *u = [NSURL URLWithString:[NSString stringWithUTF8String:argv[1]]];
        int r = openURL((CFURLRef)u);
        printf("openURL(%s) -> %d\n", argv[1], r);
    } else {
        SBSLaunchIDFn launch = (SBSLaunchIDFn)dlsym(h, "SBSLaunchApplicationWithIdentifier");
        if (!launch) {
            printf("no launch symbol\n");
            [pool drain];
            return 1;
        }
        int r = launch(CFSTR("com.apple.mobilesafari"), false);
        printf("launch Safari -> %d\n", r);
    }
    [pool drain];
    return 0;
}
