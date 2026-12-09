package proxy

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

func isModernImage(ctype string) bool {
	return ctype == "image/webp" || ctype == "image/avif" || ctype == "image/avifs"
}

func looksLikeModernImage(b []byte) bool {
	if len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return true
	}
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		brand := string(b[8:12])
		if brand == "avif" || brand == "avis" {
			return true
		}
	}
	return false
}

// transcodeImage decodes WebP/AVIF and returns a JPEG or PNG that iPhone OS
// 3.1.3 WebKit can display.
func (p *Proxy) transcodeImage(body []byte) ([]byte, string, bool) {
	var (
		img image.Image
		err error
	)
	switch {
	case len(body) >= 12 && string(body[0:4]) == "RIFF" && string(body[8:12]) == "WEBP":
		img, err = webp.Decode(bytes.NewReader(body))
	case len(body) >= 12 && string(body[4:8]) == "ftyp":
		img, err = decodeAVIF(body)
	default:
		img, err = webp.Decode(bytes.NewReader(body))
		if err != nil {
			img, err = decodeAVIF(body)
		}
	}
	if err != nil || img == nil {
		p.opts.Logf("image transcode: decode failed: %v", err)
		return nil, "", false
	}
	if p.opts.MaxImageDim > 0 {
		img = shrink(img, p.opts.MaxImageDim)
	}
	var buf bytes.Buffer
	if hasAlpha(img) {
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", false
		}
		return buf.Bytes(), "image/png", true
	}
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, "", false
	}
	return buf.Bytes(), "image/jpeg", true
}

func shrink(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxDim && h <= maxDim {
		return src
	}
	scale := float64(maxDim) / float64(w)
	if h > w {
		scale = float64(maxDim) / float64(h)
	}
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}

func hasAlpha(img image.Image) bool {
	switch m := img.(type) {
	case *image.NRGBA:
		for i := 3; i < len(m.Pix); i += 4 {
			if m.Pix[i] != 0xff {
				return true
			}
		}
	case *image.RGBA:
		for i := 3; i < len(m.Pix); i += 4 {
			if m.Pix[i] != 0xff {
				return true
			}
		}
	case *image.Paletted:
		for _, c := range m.Palette {
			if _, _, _, a := c.RGBA(); a < 0xffff {
				return true
			}
		}
	case *image.NRGBA64:
		for i := 6; i < len(m.Pix); i += 8 {
			if m.Pix[i] != 0xff || m.Pix[i+1] != 0xff {
				return true
			}
		}
	}
	return false
}

// decodeAVIF uses an external decoder when available. The main TetherBack
// binary stays pure Go; AVIF is optional and degrades cleanly when no helper
// is installed.
func decodeAVIF(data []byte) (image.Image, error) {
	dir, err := os.MkdirTemp("", "tetherback-avif-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.avif")
	out := filepath.Join(dir, "out.png")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	type attempt struct {
		name string
		args []string
	}
	attempts := []attempt{
		{"avifdec", []string{in, out}},
		{"ffmpeg", []string{"-nostdin", "-v", "error", "-y", "-i", in, "-frames:v", "1", out}},
		{"magick", []string{in, out}},
		{"convert", []string{in, out}},
	}
	if runtime.GOOS == "darwin" {
		attempts = append(attempts, attempt{"sips", []string{"-s", "format", "png", in, "--out", out}})
	}
	var lastErr error = os.ErrNotExist
	for _, a := range attempts {
		exe, err := exec.LookPath(a.name)
		if err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, exe, a.args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			lastErr = err
			continue
		}
		f, err := os.Open(out)
		if err != nil {
			lastErr = err
			continue
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err == nil {
			return img, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
