package player

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/waygu-music-plugin/sdk/pluginapi"

	"waygu-music/internal/player/dlna"
	"waygu-music/internal/player/mpv"
)

var mpvSourceID atomic.Uint64

type mpvPrepared struct {
	entry  int64
	index  int
	ctx    context.Context
	cancel context.CancelFunc
	info   *pluginapi.Stream
}

func mpvReplayGain(configured string, prefs pluginapi.AudioPreferences, info *pluginapi.Stream) (string, float64) {
	var db float64
	if prefs.Normalize && info != nil && info.Gain != 0 {
		db = info.Gain + normPreamp
	}
	mode := prefs.ReplayGainMode
	if mode == "" {
		mode = configured
	}
	if mode != "track" && mode != "album" {
		mode = "no"
	}
	if db != 0 && mode == "no" {
		mode = "track"
	}
	return mode, db
}

// Detect the original address before routing it through the loopback proxy.
// Public URLs and host names of unknown locality retain the larger buffer.
func mpvBufferOptions(source string) []string {
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return nil
	}
	ip = ip.Unmap()
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return []string{"demuxer-max-bytes=8MiB", "demuxer-max-back-bytes=4MiB"}
	}
	return nil
}

// Each native entry gets its own proxy registration and playback lifetime.
func (p *Player) mpvURL(ctx context.Context, t *pluginapi.Track, media playbackSource) string {
	playURL := media.location()
	if p.dlnaCtrl == nil || p.dlnaCtrl.Proxy() == nil ||
		(!strings.HasPrefix(playURL, "http://") && !strings.HasPrefix(playURL, "https://")) {
		return playURL
	}
	proxy := p.dlnaCtrl.Proxy()
	ext := media.info.Type
	if ext == "" {
		ext = t.Format
	}
	trackID := fmt.Sprintf("mpv-%d-%d", t.ID, mpvSourceID.Add(1))
	if ext = strings.TrimPrefix(ext, "."); ext != "" {
		trackID += "." + ext
	}
	proxy.Register(trackID, dlna.StreamSource{
		RemoteURL:   playURL,
		Header:      media.info.Header,
		Renew:       media.info.Renew,
		ContentType: dlna.FormatToMIME(media.info.Type),
	})
	context.AfterFunc(ctx, func() { proxy.Unregister(trackID) })
	return proxy.LocalURL(trackID)
}

func (p *Player) nextMPVIndex() (int, bool) {
	if p.at < 0 || p.repeat == RepeatOne || len(p.order) < 2 {
		return 0, false
	}
	at := p.at + 1
	if at < len(p.order) {
		return p.order[at], true
	}
	if p.repeat == RepeatAll && p.feed == nil {
		return p.order[0], true
	}
	return 0, false
}

func (p *Player) discardMPVNext() {
	if next := p.mpvNext; next != nil {
		p.mpvNext = nil
		if e := p.mpvOut; e != nil && next.entry != 0 {
			e.RemoveEntry(next.entry)
		}
		next.cancel()
	}
}

func (p *Player) prefetchNextMPV() {
	engine := p.mpvOut
	index, ok := p.nextMPVIndex()
	if !ok || !p.mpvCfg.Gapless || !p.UsingMPV() || engine == nil || p.mpvEntry == 0 || p.mpvNext != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	next := &mpvPrepared{index: index, ctx: ctx, cancel: cancel}
	p.mpvNext = next
	gen := p.gen
	track := p.queue[index]
	prefs := p.playbackPreferences(&track)
	go func() {
		media, ok := p.openNextOutput(ctx, track, prefs.Quality)
		p.post(func() {
			if p.mpvNext != next {
				return
			}
			index, valid := p.nextMPVIndex()
			if !ok || !valid || p.gen != gen || p.mpvOut != engine || index != next.index {
				p.discardMPVNext()
				return
			}
			mode, db := mpvReplayGain(p.mpvCfg.ReplayGain, prefs, media.info)
			options := append(mpvBufferOptions(media.location()),
				"replaygain="+mode,
				fmt.Sprintf("replaygain-preamp=%.2f", db),
				fmt.Sprintf("replaygain-fallback=%.2f", db),
				"replaygain-clip=yes",
			)
			id, err := engine.AppendEntry(p.mpvURL(ctx, &track, media), options)
			if err != nil {
				p.discardMPVNext()
				return
			}
			next.entry, next.info = id, media.info
		})
	}()
}

func (p *Player) bindMPVEvents(engine *mpv.Engine) {
	engine.OnPlaybackRestart(func(entry int64) {
		p.post(func() {
			if p.mpvOut != engine || p.mpvEntry == 0 || p.mpvEntry != entry {
				return
			}
			p.mpvRetryEntry = 0
			if p.mpvPrevious != 0 {
				engine.RemoveEntry(p.mpvPrevious)
				p.mpvPrevious = 0
			}
			p.sync()
		})
	})
	engine.OnEndFile(func(entry int64, reason mpv.EndFileReason) {
		p.post(func() {
			if p.mpvOut != engine || p.mpvEntry == 0 || entry != p.mpvEntry {
				return
			}
			switch reason {
			case mpv.EndFileReasonEOF:
				if !p.adoptMPVNext() {
					p.discardMPVNext()
					p.ended()
				}
			case mpv.EndFileReasonError:
				if p.mpvRetryEntry == entry {
					// A prepared URL may expire before MPV actually plays it.
					p.loadTrack(p.at, 0, p.playing, 0, p.started)
					return
				}
				p.discardMPVNext()
				p.err = "音频加载或解码失败"
				p.playing = false
				p.sync()
			}
		})
	})
}

func (p *Player) adoptMPVNext() bool {
	next := p.mpvNext
	index, ok := p.nextMPVIndex()
	if !ok || next == nil || next.entry == 0 || next.info == nil || next.index != index {
		return false
	}
	if p.cancelLoad != nil {
		p.cancelLoad()
	}
	p.mpvNext = nil
	p.mpvPrevious, p.mpvEntry, p.mpvRetryEntry = p.mpvEntry, next.entry, next.entry
	at := p.at + 1
	if at >= len(p.order) {
		at = 0
	}
	p.seeking = false
	track := p.queue[index]
	p.beginTrack(at, &track, next.ctx, next.cancel, p.playing, 0, false, next.info)
	p.applyGain()
	if p.playing {
		p.markStarted()
	}
	p.sync()
	p.prefetchNextMPV()
	return true
}
