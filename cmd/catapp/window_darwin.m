//go:build darwin

// Native multi-window shell for catapp.
//
// The app used to be one webview_go window, and webview_go is one window per
// process by construction: its cocoa backend makes each instance NSApp's
// delegate, owns applicationShouldTerminateAfterLastWindowClosed:, and Run() is
// [NSApp run] — a second webview.New in the same process replaces the first's
// delegate. That is fine for a single window and impossible for several.
//
// So the windows are built here instead: one NSWindow + WKWebView each, all
// sharing the default website data store so the hsess cookie a thin client
// holds per host is one cookie jar across windows (as it already is across
// navigations). The server does the rest — each connection is a view
// on one workspace (?ws=<id>), so N windows over one session is a URL away.
//
//   ┌ NSApp ─────────────────────────────────────────────────────┐
//   │  CatsAppDelegate  (quit → catappCleanup; last window quits) │
//   │  ┌ CatsWindowController ─┐  ┌ CatsWindowController ─┐       │
//   │  │ WKWebView  ?ws=w1     │  │ WKWebView  ?ws=w2     │  …    │
//   │  └───────────────────────┘  └───────────────────────┘       │
//   │        shared WKWebsiteDataStore (one cookie jar)           │
//   └────────────────────────────────────────────────────────────┘
//
// Two bridges ride every window's configuration:
//
//   * catsClip — the native pasteboard (WKWebView cripples
//     navigator.clipboard). A reply-capable handler, so the page's
//     window.catsClipRead() is still a promise.
//   * catsApp — the connect form's fire-and-forget callbacks, in remote mode,
//     and the certificate trust page's (certpin.go).
//   * catsBoot — the page's own startup phases, which the startup window shows
//     as the last steps of the launch (splash_darwin.go). The page calls it
//     only if it is there, so a browser is unaffected.
//
// window.open from the page (the sidebar's "open in new window") is intercepted
// in WKUIDelegate and becomes a native window, which is how the app gets the
// feature with no app-specific JS at all.

#import <Cocoa/Cocoa.h>
#import <Security/Security.h>
#import <WebKit/WebKit.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

// Roomy default that still fits a laptop; every window after the first is
// cascaded off it by AppKit.
static const CGFloat kDefaultW = 1280;
static const CGFloat kDefaultH = 820;

@interface CatsWindowController : NSWindowController <NSWindowDelegate,
                                                      WKUIDelegate,
                                                      WKNavigationDelegate,
                                                      WKScriptMessageHandler,
                                                      WKScriptMessageHandlerWithReply>
@property(nonatomic, strong) WKWebView *web;
// failedURL is the page this window was asked to show and could not load — set
// when a navigation fails, cleared when one finishes. A window opened or
// reloaded while catway is down has no document to run the backend overlay's
// scripts in, so this is how catsReloadFailedWindows knows it has something to
// retry once catway is back, and how the restore list still knows which
// workspace a blank window was meant to show. copy, not strong: under MRC the
// synthesized setter is what retains and releases it.
@property(nonatomic, copy) NSURL *failedURL;
@end

// gWindows holds a strong reference to every open controller: an
// NSWindowController that nobody retains is deallocated the moment the last
// autorelease pool drains, taking its window with it.
static NSMutableArray<CatsWindowController *> *gWindows = nil;
static NSString *gAppName = @"Cats";
// gWindowTitle is what a freshly opened window is called. The thin client sets
// it to "Cats Mux — <host>" so a restored window says which catway it is on
// before its page has finished loading.
static NSString *gWindowTitle = @"Cats Mux";

// --- global ownership -----------------------------------------------------------
//
// cgo compiles this file WITHOUT ARC — it passes no -fobjc-arc, and the flag is
// a package-wide CFLAG here, so it would land on cgo's generated C too. Nothing
// in this file is retained for us.
//
// Locals are unaffected: every entry point runs inside an @autoreleasepool that
// outlives them. A GLOBAL is not. Assigned the result of a convenience
// constructor ([NSMutableArray array], [NSString stringWithUTF8String:]) it
// holds a +0, pool-owned object that is deallocated when that pool drains at
// the closing brace — leaving the global pointing at freed memory:
//
//   catsAppStart:        gWindows = [NSMutableArray array];   // +0, pool-owned
//   } // pool drains ────────────────────────────────────────► gWindows dangles
//   catsSetWindowTitle:  for (wc in gWindows) { ... }         // reads freed memory
//
// which is a hard SIGSEGV on the next read, not the nil-message no-op that a
// merely-empty global would be. So every global here is assigned a +1 object and
// owns it for the life of the process. The two helpers below are that rule for
// the string globals, which are also reassigned (a thin client retitles every
// window each time it connects somewhere else).

// catsOwnedString copies a C string into an NSString this file owns (+1). Never
// nil — these become window titles, and a nil title is not what a caller who
// passed a bad byte sequence meant.
static NSString *catsOwnedString(const char *s) {
    NSString *out = s ? [[NSString alloc] initWithUTF8String:s] : nil;
    return out ? out : [[NSString alloc] init];
}

// catsSetTitleGlobal replaces gWindowTitle and releases the string it held.
// Releasing the previous value is safe on the very first call too: the
// initializer above is a compile-time constant string, whose release is a no-op.
// The windows themselves are unaffected — NSWindow.title is a copy property, so
// a window that was given the old title still owns its own.
static void catsSetTitleGlobal(const char *cTitle) {
    NSString *prev = gWindowTitle;
    gWindowTitle = catsOwnedString(cTitle);
    [prev release];
}

// --- shared configuration ------------------------------------------------------

// catsUserScript defines the page-side half of both bridges. Injected at
// document start into every window, so a page reload (or a navigation to
// another catway) never loses them.
static NSString *const kBridgeJS =
    @"window.catsClipWrite = (t) => window.webkit.messageHandlers.catsClip.postMessage({op:'write',text:String(t)});\n"
    @"window.catsClipRead  = ()  => window.webkit.messageHandlers.catsClip.postMessage({op:'read'});\n"
    @"window.catsConnect = (u,l,f) => window.webkit.messageHandlers.catsApp.postMessage({op:'connect',url:String(u),label:String(l||''),fp:String(f||'')});\n"
    @"window.catsForget  = (u)   => window.webkit.messageHandlers.catsApp.postMessage({op:'forget',url:String(u)});\n"
    @"window.catsCancel  = ()    => window.webkit.messageHandlers.catsApp.postMessage({op:'cancel'});\n"
    // The certificate trust page (certpin.go): pin the certificate it shows, or
    // go back to the list of catways.
    @"window.catsTrust   = (f)   => window.webkit.messageHandlers.catsApp.postMessage({op:'trust',fp:String(f||'')});\n"
    @"window.catsPick    = ()    => window.webkit.messageHandlers.catsApp.postMessage({op:'pick'});\n"
    @"window.catsRestartBackend = () => window.webkit.messageHandlers.catsApp.postMessage({op:'restart'});\n"
    @"window.catsBoot = (p,d) => window.webkit.messageHandlers.catsBoot.postMessage({phase:String(p),detail:String(d||'')});\n"
    // The settings screen's app tab (33-settings.js): the launcher's own
    // section of config.json, which only this process can reach — in remote
    // mode the page's catway is on another machine. Promise-shaped, like the
    // clipboard read, because the screen waits for the answer.
    @"window.catsAppSettingsGet = ()  => window.webkit.messageHandlers.catsSettings.postMessage({op:'get'});\n"
    @"window.catsAppSettingsSet = (j) => window.webkit.messageHandlers.catsSettings.postMessage({op:'set',json:String(j)});\n";

static WKWebViewConfiguration *catsConfig(CatsWindowController *owner) {
    WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
    // The DEFAULT data store, deliberately: it is persistent and shared by every
    // WKWebView in the process, which is what makes one login cookie serve every
    // window of a thin client. (WKProcessPool used to be the other half of that
    // sharing; since macOS 12 it is a deprecated no-op — every web view in a
    // process already shares one, so there is nothing left to set.)
    cfg.websiteDataStore = [WKWebsiteDataStore defaultDataStore];

    WKUserContentController *ucc = cfg.userContentController;
    [ucc addScriptMessageHandlerWithReply:owner
                             contentWorld:[WKContentWorld pageWorld]
                                     name:@"catsClip"];
    [ucc addScriptMessageHandlerWithReply:owner
                             contentWorld:[WKContentWorld pageWorld]
                                     name:@"catsSettings"];
    [ucc addScriptMessageHandler:owner name:@"catsApp"];
    [ucc addScriptMessageHandler:owner name:@"catsBoot"];
    [ucc addUserScript:[[WKUserScript alloc] initWithSource:kBridgeJS
                                              injectionTime:WKUserScriptInjectionTimeAtDocumentStart
                                           forMainFrameOnly:NO]];
    return cfg;
}

@implementation CatsWindowController

- (instancetype)initWithFrame:(NSRect)frame {
    NSUInteger style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                       NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
    NSWindow *win = [[NSWindow alloc] initWithContentRect:frame
                                                styleMask:style
                                                  backing:NSBackingStoreBuffered
                                                    defer:NO];
    self = [super initWithWindow:win];
    if (!self) {
        return nil;
    }
    win.delegate = self;
    win.releasedWhenClosed = NO; // gWindows owns the lifetime, not AppKit
    win.title = gWindowTitle;
    // NOT setFrameAutosaveName: it keys by a fixed name, and N windows need N
    // frames whose names we choose — the restore list in app.json is that.
    self.web = [[WKWebView alloc] initWithFrame:win.contentView.bounds
                                  configuration:catsConfig(self)];
    self.web.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
    self.web.UIDelegate = self;
    self.web.navigationDelegate = self;
    win.contentView = self.web;
    return self;
}

// --- window.open → a native window ---------------------------------------------

static BOOL catsSameOrigin(NSURL *a, NSURL *b);
//
// The page's "open in new window" is a plain window.open(location.pathname +
// "?ws=" + id). Returning nil here would make it a blocked popup; opening a real
// window instead is how the sidebar action works in the app with zero
// app-specific JS. Returning nil AFTER loading the URL ourselves is the
// documented way to say "handled, don't make a second web view".
- (WKWebView *)webView:(WKWebView *)webView
    createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration
               forNavigationAction:(WKNavigationAction *)navigationAction
                    windowFeatures:(WKWindowFeatures *)windowFeatures {
    NSURL *url = navigationAction.request.URL;
    if (!url) {
        return nil;
    }
    // window.open serves two different things: the page opening ANOTHER VIEW
    // OF ITSELF (same origin, "?ws=<id>"), and the page following a link a
    // terminal printed (an OSC 8 hyperlink, or a ⌘-clicked plain URL). The
    // first is a Cats window. The second is the user's browser: loading
    // someone else's site inside a Cats window would give it the window
    // chrome, the cookie jar and the bridges the app's own page has, and it
    // is not what a click on a link in a terminal means anywhere else.
    // Origin (scheme + host + port) is the line between the two.
    if (catsSameOrigin(url, webView.URL)) {
        catappOpenWindowURL((char *)[[url absoluteString] UTF8String]);
    } else {
        [[NSWorkspace sharedWorkspace] openURL:url];
    }
    return nil;
}

// catsSameOrigin reports whether two URLs share scheme, host and port. A nil
// or host-less page URL (a literal-HTML window such as the connect form) has
// no origin of its own, so nothing counts as same-origin with it and every
// link it opens goes to the browser. Ports compare by the scheme's default
// when omitted, so http://h/ and http://h:80/ agree.
static BOOL catsSameOrigin(NSURL *a, NSURL *b) {
    if (!a.host || !b.host) {
        return NO;
    }
    if ([a.scheme caseInsensitiveCompare:b.scheme] != NSOrderedSame ||
        [a.host caseInsensitiveCompare:b.host] != NSOrderedSame) {
        return NO;
    }
    NSInteger (^port)(NSURL *) = ^NSInteger(NSURL *u) {
        if (u.port) return u.port.integerValue;
        return [u.scheme caseInsensitiveCompare:@"https"] == NSOrderedSame ? 443 : 80;
    };
    return port(a) == port(b);
}

- (void)webView:(WKWebView *)webView
    runJavaScriptAlertPanelWithMessage:(NSString *)message
                      initiatedByFrame:(WKFrameInfo *)frame
                     completionHandler:(void (^)(void))completionHandler {
    NSAlert *a = [[NSAlert alloc] init];
    a.messageText = message;
    [a runModal];
    completionHandler();
}

// --- bridges --------------------------------------------------------------------

// catsClip: the native pasteboard, with a reply so the page keeps its promise
// shape (window.catsClipRead() is awaited by the paste path).
// catsSettings: the launcher's config section for the settings screen — get
// replies with the section as JSON, set with "" or an error message.
- (void)userContentController:(WKUserContentController *)ucc
      didReceiveScriptMessage:(WKScriptMessage *)message
                        replyHandler:(void (^)(id, NSString *))replyHandler {
    NSDictionary *m = [message.body isKindOfClass:[NSDictionary class]] ? message.body : nil;
    NSString *op = m[@"op"];
    if ([message.name isEqualToString:@"catsSettings"]) {
        char *out = NULL;
        if ([op isEqualToString:@"get"]) {
            out = catappSettingsGet();
        } else if ([op isEqualToString:@"set"]) {
            NSString *json = m[@"json"] ?: @"";
            out = catappSettingsSet((char *)[json UTF8String]);
        } else {
            replyHandler(nil, @"unknown settings op");
            return;
        }
        NSString *s = out ? [NSString stringWithUTF8String:out] : @"";
        free(out); // both exports hand over a C.CString
        replyHandler(s, nil);
        return;
    }
    if ([op isEqualToString:@"write"]) {
        NSString *text = m[@"text"] ?: @"";
        catappClipWrite((char *)[text UTF8String]);
        replyHandler(nil, nil);
        return;
    }
    if ([op isEqualToString:@"read"]) {
        char *out = catappClipRead();
        NSString *s = out ? [NSString stringWithUTF8String:out] : @"";
        free(out); // catappClipRead hands over a C.CString
        replyHandler(s, nil);
        return;
    }
    replyHandler(nil, @"unknown clipboard op");
}

// The two fire-and-forget bridges share one handler, told apart by name:
// catsApp is the connect form's callbacks (the form navigates as a result of
// what Go does, not of a return value) plus the backend overlay's restart
// button, and catsBoot is the page reporting how
// far its own startup has got.
- (void)userContentController:(WKUserContentController *)ucc
      didReceiveScriptMessage:(WKScriptMessage *)message {
    NSDictionary *m = [message.body isKindOfClass:[NSDictionary class]] ? message.body : nil;
    if ([message.name isEqualToString:@"catsBoot"]) {
        NSString *phase = m[@"phase"] ?: @"";
        NSString *detail = m[@"detail"] ?: @"";
        catappBootPhase((char *)[phase UTF8String], (char *)[detail UTF8String]);
        return;
    }
    NSString *op = m[@"op"] ?: @"";
    NSString *url = m[@"url"] ?: @"";
    NSString *label = m[@"label"] ?: @"";
    NSString *fp = m[@"fp"] ?: @"";
    catappConnectForm((char *)[op UTF8String], (char *)[url UTF8String],
                      (char *)[label UTF8String], (char *)[fp UTF8String]);
}

// --- certificate pinning --------------------------------------------------------
//
// The decision is Go's (certpin.go, which also draws the diagram); this is the
// WebKit plumbing around it. WebKit raises a server-trust challenge for each
// TLS connection a window makes — the page load, and the WebSocket the page
// then opens — and without this method it applies its default evaluation, which
// refuses catway's self-signed certificate and leaves a blank window.

// Verdicts from catappServerTrust — keep in step with trustVerdict in certpin.go.
enum {
    kCatsTrustDefault = 0,
    kCatsTrustPinned = 1,
    kCatsTrustMismatch = 2,
    kCatsTrustUnpinned = 3,
};

// catsLeafDER returns the server's own certificate (the chain's first entry)
// as DER — what a pin is the SHA-256 of. Autoreleased; nil if the trust holds
// no certificate.
static NSData *catsLeafDER(SecTrustRef trust) {
    SecCertificateRef leaf = NULL;
    if (@available(macOS 12.0, *)) {
        CFArrayRef chain = SecTrustCopyCertificateChain(trust);
        if (chain && CFArrayGetCount(chain) > 0) {
            leaf = (SecCertificateRef)CFRetain(CFArrayGetValueAtIndex(chain, 0));
        }
        if (chain) {
            CFRelease(chain);
        }
    } else {
        // The pre-12 spelling of the same read. Deprecated, not removed, and
        // only reached on a system that has nothing newer.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        if (SecTrustGetCertificateCount(trust) > 0) {
            SecCertificateRef c = SecTrustGetCertificateAtIndex(trust, 0);
            leaf = c ? (SecCertificateRef)CFRetain(c) : NULL;
        }
#pragma clang diagnostic pop
    }
    if (!leaf) {
        return nil;
    }
    CFDataRef der = SecCertificateCopyData(leaf);
    CFRelease(leaf);
    // Toll-free bridged; autorelease balances the Copy (this file is MRC).
    return der ? [(NSData *)der autorelease] : nil;
}

typedef void (^CatsTrustReply)(NSURLSessionAuthChallengeDisposition, NSURLCredential *);

// catsRefuseCertificate cancels the connection and puts the page explaining
// why in its place. The page comes from Go BEFORE the cancel: building it ends
// startup (certpin.go), so the failed navigation the cancel produces is not
// then reported as a failed launch.
//
// The page is loaded on the next turn of the main queue rather than inline:
// the navigation being refused is still in flight inside this callback, and a
// new load started from here would race its teardown.
static void catsRefuseCertificate(WKWebView *webView, NSURLProtectionSpace *space, NSData *der,
                                  CatsTrustReply reply) {
    @autoreleasepool {
        char *html = catappTrustPage((char *)[space.host UTF8String], (int)space.port,
                                     (void *)der.bytes, (int)der.length);
        NSString *page = html ? [[[NSString alloc] initWithUTF8String:html] autorelease] : nil;
        free(html); // catappTrustPage hands over a C.CString
        reply(NSURLSessionAuthChallengeCancelAuthenticationChallenge, nil);
        if (page) {
            // The block's copy retains webView and page (MRC block semantics),
            // so neither can go away before it runs.
            dispatch_async(dispatch_get_main_queue(), ^{
              [webView loadHTMLString:page baseURL:nil];
            });
        }
    }
}

- (void)webView:(WKWebView *)webView
    didReceiveAuthenticationChallenge:(NSURLAuthenticationChallenge *)challenge
                    completionHandler:(CatsTrustReply)completionHandler {
    NSURLProtectionSpace *space = challenge.protectionSpace;
    SecTrustRef trust = space.serverTrust;
    // Only the server's certificate is ours to judge. HTTP auth and client
    // certificates keep WebKit's handling (catway asks for neither).
    if (![space.authenticationMethod isEqualToString:NSURLAuthenticationMethodServerTrust] || !trust) {
        completionHandler(NSURLSessionAuthChallengePerformDefaultHandling, nil);
        return;
    }
    NSData *der = catsLeafDER(trust);
    if (!der) {
        completionHandler(NSURLSessionAuthChallengePerformDefaultHandling, nil);
        return;
    }
    int verdict = catappServerTrust((char *)[space.host UTF8String], (int)space.port,
                                    (void *)der.bytes, (int)der.length);
    switch (verdict) {
    case kCatsTrustPinned:
        // The pin replaces the chain and hostname checks: this exact
        // certificate is the one the user chose to trust for this endpoint.
        completionHandler(NSURLSessionAuthChallengeUseCredential,
                          [NSURLCredential credentialForTrust:trust]);
        return;
    case kCatsTrustMismatch:
        catsRefuseCertificate(webView, space, der, completionHandler);
        return;
    case kCatsTrustUnpinned:
        // No pin: the system's evaluation decides, and only its failure turns
        // into the trust page. Async, because evaluation can go to the network
        // (revocation, fetching an intermediate) and this is the main thread.
        // The result comes back on the main queue — the queue this is called
        // on, as the API requires — where Go's state is safe to touch.
        SecTrustEvaluateAsyncWithError(trust, dispatch_get_main_queue(),
                                       ^(SecTrustRef t, bool ok, CFErrorRef err) {
                                         if (ok) {
                                             completionHandler(
                                                 NSURLSessionAuthChallengePerformDefaultHandling, nil);
                                         } else {
                                             catsRefuseCertificate(webView, space, der, completionHandler);
                                         }
                                       });
        return;
    default:
        completionHandler(NSURLSessionAuthChallengePerformDefaultHandling, nil);
    }
}

// --- navigation, as a startup signal --------------------------------------------
//
// The launcher's own work ends when it hands a URL to a web view; whether that
// URL turns into a page is the next thing that can go wrong, and it is
// invisible from Go. These two report it to the startup log — the first page to
// finish loading closes the "opening the window" step, and a page that cannot
// load at all fails it. Both are ignored once startup is over
// (splash_darwin.go), so ordinary navigation later costs nothing.

//
// The same two callbacks also keep failedURL, which outlives startup: it is what
// lets a window that could not load be retried when catway comes back.

- (void)webView:(WKWebView *)webView didFinishNavigation:(WKNavigation *)navigation {
    self.failedURL = nil;
    catappWindowDidLoad();
}

- (void)webView:(WKWebView *)webView
    didFailProvisionalNavigation:(WKNavigation *)navigation
                       withError:(NSError *)error {
    [self noteFailedLoad:error];
    catappWindowLoadFailed((char *)[[error localizedDescription] UTF8String]);
}

- (void)webView:(WKWebView *)webView
    didFailNavigation:(WKNavigation *)navigation
            withError:(NSError *)error {
    [self noteFailedLoad:error];
    catappWindowLoadFailed((char *)[[error localizedDescription] UTF8String]);
}

// noteFailedLoad records which URL a failed navigation was for, so it can be
// loaded again on catwayBack.
//
// Only network failures count. A cancelled load (NSURLErrorCancelled) is one a
// newer navigation superseded — that navigation reports its own outcome, and
// retrying the cancelled one later would drag the window back to where it was.
// WebKitErrorDomain failures (a policy decision, an unsupported content type)
// would fail the same way on a retry, so they are not worth one.
//
// The URL comes from the error rather than webView.URL: after a failed
// provisional load, webView.URL is still whatever page was committed before —
// nil for a new window, which is exactly the case this is for.
- (void)noteFailedLoad:(NSError *)error {
    if (![error.domain isEqualToString:NSURLErrorDomain] || error.code == NSURLErrorCancelled) {
        return;
    }
    NSURL *url = error.userInfo[NSURLErrorFailingURLErrorKey];
    if (![url isKindOfClass:[NSURL class]]) {
        url = self.web.URL;
    }
    if (url) {
        self.failedURL = url;
    }
}

// --- lifetime -------------------------------------------------------------------

- (void)windowWillClose:(NSNotification *)note {
    // Tear the handlers down explicitly: WKUserContentController retains its
    // message handlers, and a controller that outlived its window would keep the
    // whole web view alive with it.
    WKUserContentController *ucc = self.web.configuration.userContentController;
    [ucc removeScriptMessageHandlerForName:@"catsClip" contentWorld:[WKContentWorld pageWorld]];
    [ucc removeScriptMessageHandlerForName:@"catsSettings" contentWorld:[WKContentWorld pageWorld]];
    [ucc removeScriptMessageHandlerForName:@"catsApp"];
    [ucc removeScriptMessageHandlerForName:@"catsBoot"];
    self.web.UIDelegate = nil;
    self.web.navigationDelegate = nil;
    self.failedURL = nil; // releases it; there is no dealloc to do so
    [gWindows removeObject:self];
    // Closing a window closes nothing in the session — the workspace it showed
    // keeps running on the server. All that changes here is the restore list.
    catappWindowsChanged();
}

- (void)windowDidMove:(NSNotification *)note { catappWindowsChanged(); }
- (void)windowDidResize:(NSNotification *)note { catappWindowsChanged(); }

@end

// --- app delegate ----------------------------------------------------------------

@interface CatsAppDelegate : NSObject <NSApplicationDelegate>
@end

@implementation CatsAppDelegate
// The last window closing reaps the backend, exactly as webview_go's Run()
// returning did. In remote mode there is nothing to reap and this is just quit.
- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender {
    return YES;
}
- (void)applicationWillTerminate:(NSNotification *)note {
    catappCleanup(); // idempotent; also reached by Cmd-Q and by a signal
}
// Clicking the Dock icon with every window closed should give you a window
// back rather than a dead icon.
- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
    if (!flag) {
        catappNewWindow();
    }
    return YES;
}
- (void)newWindow:(id)sender { catappNewWindow(); }
@end

static CatsAppDelegate *gDelegate = nil;

// --- C entry points (called from window_darwin.go) --------------------------------

// catsAppStart creates the NSApplication, installs our delegate, and makes the
// app a regular foreground app. Must run on the main thread, before any window.
void catsAppStart(const char *cAppName) {
    @autoreleasepool {
        NSString *prevName = gAppName;
        gAppName = catsOwnedString(cAppName);
        [prevName release];
        if (!gWindows) {
            gWindows = [[NSMutableArray alloc] init]; // owned for the life of the process
        }
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        if (!gDelegate) {
            gDelegate = [[CatsAppDelegate alloc] init];
        }
        [NSApp setDelegate:gDelegate];
    }
}

// catsWindowMenuTarget is what the Window menu's New Window item talks to. The
// menu is built in menu_darwin.m, which has no view of this file's classes.
id catsWindowMenuTarget(void) { return gDelegate; }

static NSRect catsFrameOrDefault(double x, double y, double w, double h) {
    if (w <= 0 || h <= 0) {
        return NSMakeRect(0, 0, kDefaultW, kDefaultH);
    }
    return NSMakeRect(x, y, w, h);
}

// catsOpenWindow opens a window on a URL at a saved frame (all zeros = "pick
// one"). A window with no saved frame is centred and then cascaded off whatever
// is already open, so a restored set does not stack into one pile.
void catsOpenWindow(const char *cURL, double x, double y, double w, double h) {
    @autoreleasepool {
        BOOL placed = (w > 0 && h > 0);
        CatsWindowController *wc =
            [[CatsWindowController alloc] initWithFrame:catsFrameOrDefault(x, y, w, h)];
        if (!placed) {
            [wc.window center];
            if (gWindows.count > 0) {
                NSWindow *last = gWindows.lastObject.window;
                NSPoint origin = NSMakePoint(NSMinX(last.frame), NSMaxY(last.frame));
                [wc.window setFrameTopLeftPoint:[wc.window cascadeTopLeftFromPoint:origin]];
            }
        }
        [gWindows addObject:wc];
        NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:cURL]];
        if (url) {
            [wc.web loadRequest:[NSURLRequest requestWithURL:url]];
        }
        [wc showWindow:nil];
        [wc.window makeKeyAndOrderFront:nil];
        catappWindowsChanged();
    }
}

// catsOpenHTMLWindow opens a window showing a literal page — the connect form
// and nothing else. base is the URL the page is treated as coming from, so its
// relative links and its origin behave.
void catsOpenHTMLWindow(const char *cHTML, const char *cTitle) {
    @autoreleasepool {
        CatsWindowController *wc =
            [[CatsWindowController alloc] initWithFrame:NSMakeRect(0, 0, 720, 560)];
        [wc.window center];
        wc.window.title = [NSString stringWithUTF8String:cTitle];
        [gWindows addObject:wc];
        [wc.web loadHTMLString:[NSString stringWithUTF8String:cHTML] baseURL:nil];
        [wc showWindow:nil];
        [wc.window makeKeyAndOrderFront:nil];
    }
}

// catsShowHTMLInKeyWindow replaces the key window's content with a literal page
// (the connect form, reached from the Connect menu while a session is open).
// Opens one if there is no window at all.
void catsShowHTMLInKeyWindow(const char *cHTML, const char *cTitle) {
    @autoreleasepool {
        for (CatsWindowController *wc in gWindows) {
            if (wc.window.isKeyWindow) {
                wc.window.title = [NSString stringWithUTF8String:cTitle];
                [wc.web loadHTMLString:[NSString stringWithUTF8String:cHTML] baseURL:nil];
                return;
            }
        }
        catsOpenHTMLWindow(cHTML, cTitle);
    }
}

// catsNavigateAll points every window at a URL and re-titles them. Connecting a
// thin client to a different catway is a different SESSION, so every window has
// to move — leaving one behind would show two servers' workspaces side by side
// with no way to tell which was which.
void catsNavigateAll(const char *cURL, const char *cTitle) {
    @autoreleasepool {
        NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:cURL]];
        catsSetTitleGlobal(cTitle);
        if (gWindows.count == 0) {
            catsOpenWindow(cURL, 0, 0, 0, 0);
            return;
        }
        for (CatsWindowController *wc in gWindows) {
            wc.window.title = gWindowTitle;
            if (url) {
                [wc.web loadRequest:[NSURLRequest requestWithURL:url]];
            }
        }
    }
}

// catsZoomKeyWindow steps the terminal font size in the FRONT window's page.
// The menu owns ⌘+/⌘-/⌘0 because Cocoa resolves them as key equivalents before
// the WKWebView sees a keydown; with several windows, "which page" is the key
// window's, not a process-global one.
//
// The cursor's position in the page goes along with the step, so the page can
// zoom the side column under it even when it has seen no pointer event yet —
// a mouse resting on the sidebar since the page loaded never fires
// pointerenter, and nothing in the DOM reports the cursor until it moves (see
// catsAdjustFont in 01-bootstrap.js). AppKit always knows it:
// mouseLocationOutsideOfEventStream is the cursor in window coordinates now,
// not as of some event, and converting it into the web view gives page CSS px
// — the view sets no pageZoom or magnification, so one point is one CSS px.
// NSView's origin is bottom-left unless the view is flipped (WKWebView is),
// and the page's is top-left, hence the guarded flip. A cursor outside the
// view (a View-menu item clicked in the menu bar) is sent as -1, -1: "no
// point", leaving the page's own hover tracking to decide.
void catsZoomKeyWindow(int delta) {
    @autoreleasepool {
        for (CatsWindowController *wc in gWindows) {
            if (wc.window.isKeyWindow) {
                NSPoint p = [wc.web convertPoint:[wc.window mouseLocationOutsideOfEventStream]
                                        fromView:nil];
                NSRect b = wc.web.bounds;
                if (![wc.web isFlipped]) {
                    p.y = NSHeight(b) - p.y;
                }
                int x = -1, y = -1;
                if (NSPointInRect(p, b)) {
                    x = (int)p.x;
                    y = (int)p.y;
                }
                NSString *js = [NSString
                    stringWithFormat:@"window.catsAdjustFont && window.catsAdjustFont(%d, %d, %d)",
                                     delta, x, y];
                [wc.web evaluateJavaScript:js completionHandler:nil];
                return;
            }
        }
    }
}

// catsEvalKeyWindow runs a script in the FRONT window's page — falling back to
// the first window when none is key (the app is active with every window
// minimized, or a sheet has focus), because a menu command the user just chose
// should land somewhere visible rather than nowhere.
void catsEvalKeyWindow(const char *cJS) {
    @autoreleasepool {
        NSString *js = [NSString stringWithUTF8String:cJS];
        if (!js || gWindows.count == 0) {
            return;
        }
        CatsWindowController *target = gWindows.firstObject;
        for (CatsWindowController *wc in gWindows) {
            if (wc.window.isKeyWindow) {
                target = wc;
                break;
            }
        }
        [target.window makeKeyAndOrderFront:nil];
        [target.web evaluateJavaScript:js completionHandler:nil];
    }
}

// catsEvalAll runs a script in every window's page — the backend overlay, which
// has to reach every window, not just the front one, because every window is
// equally disconnected when catway is down.
void catsEvalAll(const char *cJS) {
    @autoreleasepool {
        NSString *js = [NSString stringWithUTF8String:cJS];
        if (!js) {
            return;
        }
        for (CatsWindowController *wc in gWindows) {
            [wc.web evaluateJavaScript:js completionHandler:nil];
        }
    }
}

// catsReloadFailedWindows loads again every window whose last navigation failed
// (see failedURL) — the catwayBack half the overlay script cannot do, because a
// window whose first load failed has no page for a script to run in. A window
// that loaded fine is left alone: its page is still running and reconnects its
// own WebSocket.
void catsReloadFailedWindows(void) {
    @autoreleasepool {
        for (CatsWindowController *wc in gWindows) {
            if (wc.failedURL) {
                [wc.web loadRequest:[NSURLRequest requestWithURL:wc.failedURL]];
            }
        }
    }
}

// catsWindowsJSON snapshots the open windows for the restore list: the
// workspace each is showing (read off its live URL, which the page keeps in
// step with its view) and its frame. The caller owns the returned string.
char *catsWindowsJSON(void) {
    @autoreleasepool {
        NSMutableArray *out = [NSMutableArray array];
        for (CatsWindowController *wc in gWindows) {
            // A window that never loaded has no URL of its own; the one it
            // failed to load still says which workspace it is for, and saving
            // it as "" would reopen it on the primary view instead.
            NSURL *url = wc.web.URL ?: wc.failedURL;
            NSString *ws = @"";
            if (url) {
                NSURLComponents *c = [NSURLComponents componentsWithURL:url
                                                resolvingAgainstBaseURL:NO];
                for (NSURLQueryItem *q in c.queryItems) {
                    if ([q.name isEqualToString:@"ws"] && q.value) {
                        ws = q.value;
                    }
                }
            }
            NSRect f = wc.window.frame;
            [out addObject:@{@"workspace" : ws,
                             @"x" : @(f.origin.x),
                             @"y" : @(f.origin.y),
                             @"w" : @(f.size.width),
                             @"h" : @(f.size.height)}];
        }
        NSData *data = [NSJSONSerialization dataWithJSONObject:out options:0 error:nil];
        if (!data) {
            return strdup("[]");
        }
        NSString *s = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
        return strdup([s UTF8String]);
    }
}

// catsSetWindowTitle sets the title new windows open with (and retitles the
// ones already open), so switching a thin client to another catway relabels
// every window rather than only the one that navigated first.
void catsSetWindowTitle(const char *cTitle) {
    @autoreleasepool {
        catsSetTitleGlobal(cTitle);
        for (CatsWindowController *wc in gWindows) {
            wc.window.title = gWindowTitle;
        }
    }
}

int catsWindowCount(void) { return gWindows ? (int)gWindows.count : 0; }

// catsDispatchMain asks the main thread to drain Go's main-queue closures. The
// window snapshot reads NSWindow frames, which is main-thread-only, and it is
// armed from a debounce timer on some goroutine — so the hop is not optional.
void catsDispatchMain(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
      catappMainTick();
    });
}

// catsRunApp activates the app and enters the run loop. Returns when the app
// terminates (last window closed, Cmd-Q, or a signal handler's exit).
void catsRunApp(void) {
    @autoreleasepool {
        [NSApp activateIgnoringOtherApps:YES];
        [NSApp run];
    }
}
