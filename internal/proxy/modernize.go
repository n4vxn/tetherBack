package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func (p *Proxy) modernize(resp *http.Response, method string) {
	h := resp.Header
	for _, k := range []string{
		"Content-Security-Policy", "Content-Security-Policy-Report-Only",
		"Strict-Transport-Security", "Cross-Origin-Opener-Policy",
		"Cross-Origin-Embedder-Policy", "Cross-Origin-Resource-Policy",
		"Permissions-Policy", "Report-To", "NEL", "Alt-Svc",
	} {
		h.Del(k)
	}
	if method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		h.Set("X-TetherBack", "tls-proxy")
		return
	}
	body, err := readAllLimited(resp.Body, 64<<20)
	if err != nil {
		p.opts.Logf("read body %s: %v", resp.Request.URL, err)
		return
	}
	encoding := h.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		decoded, err := decodeContent(body, encoding)
		if err != nil {
			p.opts.Logf("decode %s (%s): %v", resp.Request.URL, encoding, err)
			// Pass the original bytes through; some clients may still handle it.
		} else {
			body = decoded
			h.Del("Content-Encoding")
			h.Del("Content-Length")
		}
	}
	ctype := strings.ToLower(h.Get("Content-Type"))
	if i := strings.IndexByte(ctype, ';'); i >= 0 {
		ctype = strings.TrimSpace(ctype[:i])
	}
	if ctype == "" && len(body) > 0 {
		ctype = http.DetectContentType(body)
	}
	if isModernImage(ctype) || looksLikeModernImage(body) {
		if newBody, newType, ok := p.transcodeImage(body); ok {
			body = newBody
			ctype = newType
			h.Set("Content-Type", newType)
		}
	}
	h.Set("X-TetherBack", "tls-proxy")
	h.Del("Content-Length")
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.TransferEncoding = nil
	h.Set("Content-Length", strconv.Itoa(len(body)))
}

func readAllLimited(r io.Reader, max int64) ([]byte, error) {
	lr := &io.LimitedReader{R: r, N: max + 1}
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return b, nil
}
