/* cn-url: fetch a URL through the system CFNetwork proxy (diagnostic). */
#import <Foundation/Foundation.h>

int main(int argc, char **argv) {
    NSAutoreleasePool *pool = [[NSAutoreleasePool alloc] init];
    if (argc < 2) {
        fprintf(stderr, "usage: cn-url URL\n");
        return 2;
    }
    NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:argv[1]]];
    if (!url) {
        fprintf(stderr, "bad URL\n");
        return 2;
    }
    NSURLRequest *req = [NSURLRequest requestWithURL:url
                                         cachePolicy:NSURLRequestReloadIgnoringCacheData
                                     timeoutInterval:25];
    NSURLResponse *resp = nil;
    NSError *err = nil;
    NSData *data = [NSURLConnection sendSynchronousRequest:req returningResponse:&resp error:&err];
    if (err) {
        printf("ERROR: %s\n", [[err description] UTF8String]);
        [pool drain];
        return 1;
    }
    long status = 0;
    if ([resp isKindOfClass:[NSHTTPURLResponse class]]) {
        status = (long)[(NSHTTPURLResponse *)resp statusCode];
    }
    printf("OK status=%ld bytes=%lu type=%s\n", status, (unsigned long)[data length],
           [[resp MIMEType] UTF8String] ?: "");
    if ([data length] < 512) {
        NSString *s = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
        if (s) {
            printf("%s\n", [s UTF8String]);
            [s release];
        }
    }
    [pool drain];
    return 0;
}
