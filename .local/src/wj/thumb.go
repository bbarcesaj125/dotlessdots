package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "image/jpeg"
)

const (
	thumbSize        = 720
	thumbVersion     = "v2"
	kittyPixelScale  = 10
	thumbChunkLength = 3072
)

var (
	thumbMu      sync.Mutex
	thumbPending = map[string]bool{}
	thumbSeq     atomic.Int64
)

func thumbDir() string {
	if override := os.Getenv("WJ_CACHE"); override != "" {
		return filepath.Join(expandUser(override), "thumbs")
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "wj", "thumbs")
}

func thumbCachePath(filePath string) (string, bool) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", false
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%s|%d", filePath, info.ModTime().UnixNano(), info.Size(), thumbVersion, thumbSize)))
	return filepath.Join(thumbDir(), hex.EncodeToString(sum[:])[:20]+".png"), true
}

func generateThumb(filePath, dest string) bool {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false
	}
	tmp := filepath.Join(filepath.Dir(dest), fmt.Sprintf(".%s.%d.%d.tmp.png", filepath.Base(dest), os.Getpid(), thumbSeq.Add(1)))
	defer os.Remove(tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpegthumbnailer", "-i", filePath, "-o", tmp, "-s", fmt.Sprint(thumbSize), "-q", "9", "-t", "10%")
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return false
	}
	if info, err := os.Stat(tmp); err != nil || info.Size() == 0 {
		return false
	}
	if err := os.Rename(tmp, dest); err != nil {
		return false
	}
	return true
}

// requestThumbnail returns the cached path when ready, or schedules
// generation and returns "". onReady (if non-nil) is called from a goroutine
// after a successful generation.
// ensureThumb synchronously returns the cached thumbnail path, generating it
// when missing. Used by the Qt bridge (worker thread per request).
func ensureThumb(filePath string) (string, error) {
	dest, ok := thumbCachePath(filePath)
	if !ok {
		return "", fmt.Errorf("cannot stat %s", filePath)
	}
	if fileExists(dest) {
		return dest, nil
	}
	if !generateThumb(filePath, dest) {
		return "", fmt.Errorf("thumbnail generation failed for %s", filePath)
	}
	return dest, nil
}

func requestThumbnail(filePath string, onReady func()) string {
	if filePath == "" {
		return ""
	}
	dest, ok := thumbCachePath(filePath)
	if !ok {
		return ""
	}
	if fileExists(dest) {
		return dest
	}
	if _, err := exec.LookPath("ffmpegthumbnailer"); err != nil {
		return ""
	}
	thumbMu.Lock()
	if thumbPending[dest] {
		thumbMu.Unlock()
		return ""
	}
	thumbPending[dest] = true
	thumbMu.Unlock()
	go func() {
		generated := generateThumb(filePath, dest)
		thumbMu.Lock()
		delete(thumbPending, dest)
		thumbMu.Unlock()
		if generated && onReady != nil {
			onReady()
		}
	}()
	return ""
}

func fitImage(thumbPath string, cols, rows, scale int) (image.Image, bool) {
	if cols < 2 || rows < 1 || scale < 1 {
		return nil, false
	}
	f, err := os.Open(thumbPath)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, false
	}
	boxW, boxH := cols*scale, rows*2*scale
	canvas := image.NewRGBA(image.Rect(0, 0, boxW, boxH))
	// Fill letterbox with black.
	black := image.NewUniform(color.RGBA{0, 0, 0, 255})
	xdraw.Draw(canvas, canvas.Bounds(), black, image.Point{}, xdraw.Src)
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return canvas, true
	}
	scaleX := float64(boxW) / float64(sw)
	scaleY := float64(boxH) / float64(sh)
	factor := scaleX
	if scaleY < factor {
		factor = scaleY
	}
	dw := int(float64(sw) * factor)
	dh := int(float64(sh) * factor)
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	ox := (boxW - dw) / 2
	oy := (boxH - dh) / 2
	dst := image.Rect(ox, oy, ox+dw, oy+dh)
	xdraw.CatmullRom.Scale(canvas, dst, src, sb, xdraw.Over, nil)
	return canvas, true
}

func imagePNGBytes(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func kittyTransmitSequence(pngData []byte, imageID, cols, rows, row, col int) string {
	data := base64.StdEncoding.EncodeToString(pngData)
	var chunks []string
	for i := 0; i < len(data); i += thumbChunkLength {
		end := i + thumbChunkLength
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, data[i:end])
	}
	if len(chunks) == 0 {
		chunks = []string{""}
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "\x1b[%d;%dH", row+1, col+1)
	for i, chunk := range chunks {
		m := 1
		if i == len(chunks)-1 {
			m = 0
		}
		if i == 0 {
			fmt.Fprintf(&b, "\x1b_Gf=100,t=d,a=T,q=2,i=%d,c=%d,r=%d,m=%d;%s\x1b\\", imageID, cols, rows, m, chunk)
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;%s\x1b\\", m, chunk)
		}
	}
	return b.String()
}

func kittyDeleteSequence(imageID int) string {
	if imageID == 0 {
		return "\x1b_Ga=d,d=A,q=2;\x1b\\"
	}
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2;\x1b\\", imageID)
}
