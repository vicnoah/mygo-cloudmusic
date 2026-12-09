package player

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/waygu-music-plugin/sdk/pluginapi"
)

// Revoking a PCM activation wakes an incomplete download without stopping the main decoder.
func TestPCMRevocationWakesDownloadReader(t *testing.T) {
	encoded, err := os.ReadFile("testdata/seek.flac")
	if err != nil {
		t.Fatal(err)
	}
	dl := downloaded(encoded[:len(encoded)/2])
	dl.done = false
	dl.size = int64(len(encoded))
	main, err := openStream(dl, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	activation, revoke := context.WithCancel(context.Background())
	defer revoke()
	pcm, err := openShared(context.Background(), activation, dl, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer pcm.Close()
	if n, err := pcm.Read(make([]float32, 2048)); n == 0 || err != nil {
		t.Fatalf("initial PCM = %d samples, %v", n, err)
	}
	result := make(chan error, 1)
	go func() {
		buf := make([]float32, 4096)
		for {
			if _, err := pcm.Read(buf); err != nil {
				result <- err
				return
			}
		}
	}()
	revoke()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("PCM read = %v, want cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked PCM still waits for download bytes")
	}
	if n, err := main.Read(make([]float32, 2048)); n == 0 || err != nil {
		t.Fatalf("main decoder = %d samples, %v", n, err)
	}
}

func TestFrameSize(t *testing.T) {
	// MPEG-1 layer III, 320 kbps, 44.1 kHz, no padding.
	if n := frameSize([]byte{0xff, 0xfb, 0xe0, 0x44}); n != 1044 {
		t.Errorf("frame size %d", n)
	}
	if n := frameSize([]byte{0xff, 0x00, 0xe0, 0x44}); n != 0 {
		t.Errorf("no frame: %d", n)
	}
}

// decodeAll decodes the whole of a song from its start.
func decodeAll(t *testing.T, b []byte) []float32 {
	t.Helper()
	s, err := openStream(downloaded(b), 600000)
	if err != nil {
		t.Fatal(err)
	}
	var out []float32
	buf := make([]float32, 4096)
	for {
		n, err := s.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil || n == 0 {
			return out
		}
	}
}

// maxDiff returns how far apart a and b are at most, over the length of
// the shorter.
func maxDiff(a, b []float32) float64 {
	d := 0.0
	for i := range min(len(a), len(b)) {
		d = math.Max(d, math.Abs(float64(a[i]-b[i])))
	}
	return d
}

// A seek into the middle of a 128 kbps MP3, whose frames borrow bits from
// two frames back, plays the music there, not a burst of noise.
func TestMP3SeekIsClean(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.mp3")
	if err != nil {
		t.Fatal(err)
	}
	ref := decodeAll(t, b)
	dl := downloaded(b)
	view := downloadView{download: dl, ctx: context.Background()}
	s, err := openMP3Stream(view, int64(len(ref)/2)*1000/44100)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 4096)
	for i := 1; i < 40; i++ {
		frame := s.frames * int64(i) / 41
		if err := s.SetPosition(frame); err != nil {
			t.Fatal(err)
		}
		n, _ := s.Read(buf)
		// Where the decoder started, counted in MP3 frames from the first,
		// and what it played from there on.
		var at int64
		if from := frame - preroll; from > 0 {
			off := s.start + int64(float64(dl.size-s.start)*float64(from)/float64(s.frames))
			off = findFrame(view, off)
			k := int64(0)
			for p := s.start; p < off; p += int64(frameSize(dl.peek(p, 4))) {
				k++
			}
			at = (k*1152 + preroll) * 2
		} else {
			at = frame * 2
		}
		if d := maxDiff(buf[:n], ref[at:]); d > 1e-4 {
			t.Errorf("seek to frame %d: off by up to %.3f", frame, d)
		}
	}
}

// A FLAC plays as its samples are, and a seek lands on the very sample.
func TestFLACSeek(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.flac")
	if err != nil {
		t.Fatal(err)
	}
	ref := decodeAll(t, b)
	if len(ref) != 5*44100*2 {
		t.Fatalf("decoded %d samples", len(ref))
	}
	s, err := openStream(downloaded(b), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if s.SampleRate() != 44100 || s.Len() != 5*44100 {
		t.Fatalf("rate %d, length %d", s.SampleRate(), s.Len())
	}
	buf := make([]float32, 4096)
	for _, frame := range []int64{0, 1, 4095, 4096, 50000, 123457, 200000} {
		if err := s.SetPosition(frame); err != nil {
			t.Fatal(err)
		}
		n, err := s.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if d := maxDiff(buf[:n], ref[frame*2:]); d != 0 {
			t.Errorf("seek to %d: off by up to %.4f", frame, d)
		}
	}
}

// A FLAC whose metadata block is of a length with bit 2 set plays from its
// first frame. The block's length was ORed into the 4 bytes of its header
// rather than added to them, so most of NetEase's lossless songs started 4
// bytes early, failed to decode and were skipped.
func TestFLACMetadataLength(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.flac")
	if err != nil {
		t.Fatal(err)
	}
	ref := decodeAll(t, b)
	start, err := flacDataStart(downloadView{download: downloaded(b), ctx: context.Background()})
	if err != nil {
		t.Fatal(err)
	}
	// The last block's header is no longer the last: a padding block of 6
	// bytes follows it.
	off := int64(4)
	for b[off]&0x80 == 0 {
		off += 4 + (int64(b[off+1])<<16 | int64(b[off+2])<<8 | int64(b[off+3]))
	}
	padded := append([]byte(nil), b[:start]...)
	padded[off] &^= 0x80
	padded = append(padded, 0x81, 0, 0, 6, 0, 0, 0, 0, 0, 0)
	padded = append(padded, b[start:]...)

	s, err := openStream(downloaded(padded), 5000)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 4096)
	n, err := s.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if d := maxDiff(buf[:n], ref); d != 0 {
		t.Errorf("off by up to %.4f", d)
	}
}

// A song plays as it streams into a file of the cache, rather than the
// app's memory, and the cache keeps it once it has all come in; one cut
// short leaves no file behind.
func TestStreamIntoCache(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.mp3")
	if err != nil {
		t.Fatal(err)
	}
	half := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cut" {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.Write(b[:len(b)/2])
			w.(http.Flusher).Flush()
			<-half
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	defer close(half)
	dir := t.TempDir()
	c := NewCache(dir, 1<<30)
	ref := decodeAll(t, b)

	st := &pluginapi.Stream{URL: srv.URL + "/whole", Size: int64(len(b)), Level: "exhigh", Type: "mp3"}
	s, err := openStream(c.download(t.Context(), cacheTestRef(1), st), int64(len(ref)/2)*1000/44100)
	if err != nil {
		t.Fatal(err)
	}
	var got []float32
	buf := make([]float32, 4096)
	for {
		n, err := s.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil || n == 0 {
			break
		}
	}
	s.Close()
	if d := maxDiff(got, ref); len(got) != len(ref) || d != 0 {
		t.Errorf("played %d of %d samples, off by up to %.4f", len(got), len(ref), d)
	}
	if dl, _, ok := c.lookup(cacheTestRef(1), "exhigh"); !ok {
		t.Error("not kept")
	} else {
		dl.Close()
	}

	cut := c.download(t.Context(), cacheTestRef(2), &pluginapi.Stream{URL: srv.URL + "/cut", Size: int64(len(b)), Level: "exhigh", Type: "mp3"})
	cut.waitFor(int64(len(b) / 2))
	cut.Close()
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(10 * time.Millisecond) {
		if parts, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(parts) == 0 {
			break
		}
	}
	if parts, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(parts) != 0 {
		t.Errorf("left %v", parts)
	}
	if _, _, ok := c.lookup(cacheTestRef(2), "exhigh"); ok {
		t.Error("kept a song cut short")
	}
}

// A second stream of the song, as transcribing an episode opens, decodes
// it as the one that plays does. Closing it leaves the download to the
// one that plays, and the one that plays closing leaves it what is in.
func TestSharedStream(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.mp3")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b) }))
	defer srv.Close()
	c := NewCache(t.TempDir(), 1<<30)
	ref := decodeAll(t, b)
	ms := int64(len(ref)/2) * 1000 / 44100
	readAll := func(s stream) []float32 {
		var got []float32
		buf := make([]float32, 4096)
		for {
			n, err := s.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil || n == 0 {
				return got
			}
		}
	}

	dl := c.download(t.Context(), cacheTestRef(1), &pluginapi.Stream{URL: srv.URL, Size: int64(len(b)), Level: "exhigh", Type: "mp3"})
	playing, err := openStream(dl, ms)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := openShared(context.Background(), context.Background(), dl, ms)
	if err != nil {
		t.Fatal(err)
	}
	shared.Close()
	if got := readAll(playing); len(got) != len(ref) || maxDiff(got, ref) != 0 {
		t.Errorf("played %d of %d samples after the second stream closed", len(got), len(ref))
	}
	playing.Close()

	kept, _, ok := c.lookup(cacheTestRef(1), "exhigh")
	if !ok {
		t.Fatal("not kept")
	}
	playing, _ = openStream(kept, ms)
	shared, err = openShared(context.Background(), context.Background(), kept, ms)
	if err != nil {
		t.Fatal(err)
	}
	playing.Close()
	if got := readAll(shared); len(got) != len(ref) || maxDiff(got, ref) != 0 {
		t.Errorf("decoded %d of %d samples after the stream playing closed", len(got), len(ref))
	}
	shared.Close()
	if _, err := openShared(context.Background(), context.Background(), kept, ms); err == nil {
		t.Error("shared a song let go")
	}
}

// A stream whose level would lead out of the cache's folder is played but
// not kept. The level named the file, taken as the API sent it, so a level
// of "/../../x" wrote the song and its JSON beside the cache instead.
func TestCacheKeepsOnlyKnownLevels(t *testing.T) {
	b, err := os.ReadFile("testdata/seek.mp3")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b) }))
	defer srv.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "cache")
	c := NewCache(dir, 1<<30)

	dl := c.download(t.Context(), cacheTestRef(1), &pluginapi.Stream{URL: srv.URL, Size: int64(len(b)), Level: "/../../pwned", Type: "mp3"})
	dl.waitFor(int64(len(b)))
	dl.Close()
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(10 * time.Millisecond) {
		if parts, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(parts) == 0 {
			break
		}
	}
	var outside []string
	filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() && filepath.Dir(path) != dir {
			outside = append(outside, path)
		}
		return nil
	})
	if len(outside) != 0 {
		t.Errorf("wrote %v outside the cache", outside)
	}
	if songs := c.songs(); len(songs) != 0 {
		t.Errorf("kept %v", songs)
	}
}

// A song streamed from a self-signed HTTPS server downloads, as a NAS on
// the LAN serves its files, instead of failing on the untrusted certificate.
func TestDownloadSelfSignedHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("self-signed audio"))
	}))
	defer srv.Close()

	dl := startDownloadWith(t.Context(), &pluginapi.Stream{URL: srv.URL, Size: 17}, nil, nil)
	defer dl.Close()
	got, err := io.ReadAll(&downloadReader{d: downloadView{download: dl, ctx: t.Context()}})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "self-signed audio" {
		t.Errorf("got %q, want 'self-signed audio'", got)
	}
}

// An uncached stream of unknown size can read earlier bytes after passing the memory budget.
func TestUncachedDownloadCanSeekBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		w.Write([]byte("first"))
		block := make([]byte, 64<<10)
		for range maxMemoryDownload / len(block) {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
		w.Write([]byte("last"))
	}))
	defer srv.Close()
	c := NewCache(t.TempDir(), 0)
	dl := c.download(t.Context(), cacheTestRef(1), &pluginapi.Stream{URL: srv.URL, Type: "flac"})
	defer dl.Close()
	view := downloadView{download: dl, ctx: t.Context()}
	if n, err := io.Copy(io.Discard, &downloadReader{d: view}); err != nil || n != maxMemoryDownload+9 {
		t.Fatalf("downloaded %d bytes: %v", n, err)
	}
	for offset, want := range map[int64]string{maxMemoryDownload + 5: "last", 0: "first"} {
		got := make([]byte, len(want))
		if _, err := io.ReadFull(&downloadReader{d: view, pos: offset}, got); err != nil || string(got) != want {
			t.Errorf("read at %d = %q, %v", offset, got, err)
		}
	}
	dl.mu.Lock()
	part, backing := dl.part, cap(dl.data)
	dl.mu.Unlock()
	if part == "" || backing != 0 {
		t.Fatalf("part = %q, memory = %d bytes", part, backing)
	}
	dl.Close()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		_, err := os.Stat(part)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("temporary file left behind: %v", err)
		}
	}
}

// When disks are unavailable, large or unknown-length streams cannot fill the heap.
func TestDownloadWithoutWritableStorageIsBounded(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", blocked)
	t.Setenv("TMP", blocked)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		block := make([]byte, 64<<10)
		for range maxMemoryDownload/len(block) + 2 {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	dl := startDownloadWith(t.Context(), &pluginapi.Stream{URL: srv.URL}, nil, nil)
	defer dl.Close()
	n, err := io.Copy(io.Discard, &downloadReader{d: downloadView{download: dl, ctx: t.Context()}})
	if !errors.Is(err, errDownloadStorage) || n == 0 || n > maxMemoryDownload {
		t.Fatalf("downloaded %d bytes: %v", n, err)
	}
}
