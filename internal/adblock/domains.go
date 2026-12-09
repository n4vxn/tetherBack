// Package adblock contains a small, curated tracker/ad hostname list for the
// interactive dashboard's one-key blocker.
package adblock

var domains = map[string]struct{}{
	"doubleclick.net": {}, "googlesyndication.com": {}, "googleadservices.com": {},
	"googletagmanager.com": {}, "googletagservices.com": {}, "adservice.google.com": {},
	"facebook.net": {}, "connect.facebook.net": {}, "pixel.facebook.com": {},
	"analytics.twitter.com": {}, "static.ads-twitter.com": {},
	"ads.linkedin.com": {}, "snap.licdn.com": {},
	"scorecardresearch.com": {}, "quantserve.com": {}, "quantcount.com": {},
	"chartbeat.com": {}, "chartbeat.net": {}, "newrelic.com": {},
	"hotjar.com": {}, "static.hotjar.com": {},
	"segment.io": {}, "segment.com": {}, "api.segment.io": {},
	"mixpanel.com": {}, "api.mixpanel.com": {},
	"amplitude.com": {}, "api.amplitude.com": {},
	"bugsnag.com": {}, "sentry.io": {}, "browser.sentry-cdn.com": {},
	"adnxs.com": {}, "ib.adnxs.com": {}, "rubiconproject.com": {},
	"pubmatic.com": {}, "openx.net": {}, "criteo.com": {}, "criteo.net": {},
	"taboola.com": {}, "outbrain.com": {}, "revcontent.com": {},
	"moatads.com": {}, "adsafeprotected.com": {},
	"advertising.com": {}, "adtechus.com": {}, "yieldmo.com": {},
	"3lift.com": {}, "casalemedia.com": {}, "contextweb.com": {},
	"smartadserver.com": {}, "sharethrough.com": {}, "teads.tv": {},
	"tremorhub.com": {}, "spotxchange.com": {}, "spotx.tv": {},
	"zergnet.com": {}, "mgid.com": {}, "zemanta.com": {},
	"everesttech.net": {}, "demdex.net": {}, "omtrdc.net": {},
	"krxd.net": {}, "adsrvr.org": {}, "mathtag.com": {},
}

// Domains returns a copy suitable for proxy.SetBlocklist.
func Domains() map[string]struct{} {
	out := make(map[string]struct{}, len(domains))
	for d := range domains {
		out[d] = struct{}{}
	}
	return out
}
