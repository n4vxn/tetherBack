// Package adblock contains a curated tracker/ad hostname list for the
// interactive dashboard's one-key blocker.
package adblock

var domains = map[string]struct{}{
	"doubleclick.net": {}, "googlesyndication.com": {}, "googleadservices.com": {},
	"googletagmanager.com": {}, "googletagservices.com": {}, "adservice.google.com": {},
	"google-analytics.com": {}, "ssl.google-analytics.com": {}, "www.google-analytics.com": {},
	"facebook.net": {}, "connect.facebook.net": {}, "pixel.facebook.com": {}, "graph.facebook.com": {},
	"analytics.twitter.com": {}, "static.ads-twitter.com": {},
	"ads.linkedin.com": {}, "snap.licdn.com": {},
	"scorecardresearch.com": {}, "quantserve.com": {}, "quantcast.com": {}, "quantcount.com": {},
	"chartbeat.com": {}, "chartbeat.net": {}, "newrelic.com": {},
	"hotjar.com": {}, "static.hotjar.com": {},
	"segment.io": {}, "segment.com": {}, "api.segment.io": {},
	"mixpanel.com": {}, "api.mixpanel.com": {},
	"amplitude.com": {}, "api.amplitude.com": {},
	"bugsnag.com": {}, "sentry.io": {}, "browser.sentry-cdn.com": {},
	"adnxs.com": {}, "ib.adnxs.com": {}, "rubiconproject.com": {},
	"pubmatic.com": {}, "openx.net": {}, "criteo.com": {}, "criteo.net": {},
	"taboola.com": {}, "outbrain.com": {}, "revcontent.com": {},
	"moatads.com": {}, "adsafeprotected.com": {}, "doubleverify.com": {},
	"advertising.com": {}, "adtechus.com": {}, "yieldmo.com": {},
	"3lift.com": {}, "casalemedia.com": {}, "contextweb.com": {},
	"smartadserver.com": {}, "sharethrough.com": {}, "teads.tv": {},
	"tremorhub.com": {}, "spotxchange.com": {}, "spotx.tv": {},
	"zergnet.com": {}, "mgid.com": {}, "zemanta.com": {},
	"everesttech.net": {}, "demdex.net": {}, "omtrdc.net": {},
	"krxd.net": {}, "adsrvr.org": {}, "mathtag.com": {},
	"ads.yahoo.com": {}, "amazon-adsystem.com": {}, "adsystem.com": {},
	"app-measurement.com": {}, "firebase-settings.com": {}, "firebaseinstallations.googleapis.com": {},
	"adroll.com": {}, "bidswitch.net": {}, "bluekai.com": {}, "crwdcntrl.net": {},
	"exelator.com": {}, "tapad.com": {}, "tidaltv.com": {}, "turn.com": {},
	"vindicosuite.com": {}, "yieldlab.net": {}, "zedo.com": {},
	"adition.com": {}, "adform.net": {}, "adhigh.net": {}, "admob.com": {},
	"applovin.com": {}, "appsflyer.com": {}, "branch.io": {}, "kochava.com": {},
	"adjust.com": {}, "singular.net": {}, "tenjin.io": {},
	"mc.yandex.ru": {}, "top-fwz1.mail.ru": {}, "rating.mail.ru": {},
	"counter.yadro.ru": {}, "adfox.ru": {}, "adriver.ru": {},
}

// Domains returns a copy suitable for proxy.SetBlocklist.
func Domains() map[string]struct{} {
	out := make(map[string]struct{}, len(domains))
	for d := range domains {
		out[d] = struct{}{}
	}
	return out
}
