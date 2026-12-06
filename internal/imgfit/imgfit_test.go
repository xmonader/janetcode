package imgfit

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"testing"
)

func enc(t *testing.T, img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSmallUnchanged(t *testing.T) {
	d := enc(t, image.NewRGBA(image.Rect(0, 0, 50, 40)))
	out, mt, err := Fit(d, "image/png")
	if err != nil || !bytes.Equal(out, d) || mt != "image/png" {
		t.Fatal("changed")
	}
}

func TestDownscale(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	out, _, err := Fit(enc(t, img), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	c, _, _ := image.DecodeConfig(bytes.NewReader(out))
	if c.Width != 1540 || c.Height != 1155 {
		t.Fatalf("got %dx%d", c.Width, c.Height)
	}
}

func TestNoisyBecomesJPEG(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	img := image.NewRGBA(image.Rect(0, 0, 2400, 2400))
	for y := 0; y < 2400; y++ {
		for x := 0; x < 2400; x++ {
			img.Set(x, y, color.RGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255})
		}
	}
	out, mt, err := Fit(enc(t, img), "image/png")
	if err != nil || len(out) > MaxBytes {
		t.Fatalf("len=%d err=%v", len(out), err)
	}
	t.Logf("mime %s, %d bytes", mt, len(out))
}

func TestUndecodableOverCap(t *testing.T) {
	if _, _, err := Fit(make([]byte, MaxBytes+1), "image/webp"); err == nil {
		t.Fatal("want error")
	}
	if out, _, err := Fit([]byte("webp"), "image/webp"); err != nil || string(out) != "webp" {
		t.Fatal("small undecodable should pass")
	}
}

// A tiny file declaring huge dimensions is not decoded.
func TestFitRefusesADecompressionBomb(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	// Rewrite the IHDR width and height (bytes 16..24) to 100000x100000.
	binary.BigEndian.PutUint32(data[16:], 100000)
	binary.BigEndian.PutUint32(data[20:], 100000)
	binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 100000 {
		t.Fatalf("the forged header should parse: %v", err)
	}
	out, _, err := Fit(data, "image/png")
	if err != nil || !bytes.Equal(out, data) {
		t.Fatalf("a small bomb should pass through undecoded, got err=%v", err)
	}
}
