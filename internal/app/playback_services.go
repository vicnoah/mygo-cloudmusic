package app

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/waygu-music-plugin/sdk/pluginapi"
	"github.com/waygu-music-plugin/sdk/pluginapi/artwork"
	"github.com/waygu-music-plugin/sdk/pluginapi/eq"
	"github.com/waygu-music-plugin/sdk/pluginapi/lyrics"
	"github.com/waygu-music-plugin/sdk/protocol"
)

func (h platformHost) Playback() pluginapi.PlaybackControls {
	if h.a.pl == nil {
		return nil
	}
	if h.a.playbackTrack == nil {
		h.a.playbackTrack = ui.NewSignal(h.a.pl.Current())
		h.a.playbackPlaying = ui.NewSignal(h.a.pl.Playing())
		h.a.playbackStatus = ui.NewSignal(pluginapi.ReadPlaybackView(h.a.pl))
		h.a.playbackQueue = ui.NewSignal(h.a.queueViewState())
		h.a.playbackLyrics = ui.NewSignalFunc(h.a.lyricsViewState(), sameLyricsView)
		h.a.playbackStream = ui.NewSignal(h.a.pl.Stream())
		h.a.playbackRadio = ui.NewSignal(h.a.pl.Radio())
		h.a.playbackPausedPosition = ui.NewSignal(h.a.pl.Position())
		h.a.playbackPositionRevision = ui.NewSignal(h.a.pl.PositionRevision())
	}
	_, guard := h.authorization()
	return scopedPlayback{
		PlaybackControls: h.a.pl, write: guard, track: h.a.playbackTrack,
		playing: h.a.playbackPlaying, status: h.a.playbackStatus,
		queue: h.a.playbackQueue, lyrics: h.a.playbackLyrics, stream: h.a.playbackStream,
		radio: h.a.playbackRadio, pausedPosition: h.a.playbackPausedPosition,
		positionRevision: h.a.playbackPositionRevision,
	}
}

type lyricsViewState struct {
	lines  []lyrics.Line
	loaded bool
}

func (a *app) lyricsViewState() lyricsViewState {
	lines, loaded := a.pl.Lyrics()
	return lyricsViewState{lines, loaded}
}

func sameLyricsView(a, b lyricsViewState) bool {
	return a.loaded == b.loaded && len(a.lines) == len(b.lines) &&
		(len(a.lines) == 0 || &a.lines[0] == &b.lines[0])
}

func (a *app) queueViewState() pluginapi.QueueViewState {
	rev, _ := a.pl.Revisions()
	_, at := a.pl.PlayOrder()
	return pluginapi.QueueViewState{Revision: rev, At: at, Shuffle: a.pl.Shuffle()}
}

type scopedPlayback struct {
	pluginapi.PlaybackControls
	write            func() bool
	track            *ui.Signal[*pluginapi.Track]
	playing          *ui.Signal[bool]
	status           *ui.Signal[pluginapi.PlaybackViewState]
	queue            *ui.Signal[pluginapi.QueueViewState]
	lyrics           *ui.Signal[lyricsViewState]
	stream           *ui.Signal[*pluginapi.Stream]
	radio            *ui.Signal[string]
	pausedPosition   *ui.Signal[time.Duration]
	positionRevision *ui.Signal[uint64]
}

func (p scopedPlayback) Current() *pluginapi.Track { return p.track.Get() }
func (p scopedPlayback) Playing() bool             { return p.playing.Get() }

func (p scopedPlayback) Queue() []pluginapi.Track {
	p.queue.Get()
	return p.PlaybackControls.Queue()
}

func (p scopedPlayback) PlayOrder() ([]int, int) {
	p.queue.Get()
	return p.PlaybackControls.PlayOrder()
}

func (p scopedPlayback) Lyrics() ([]lyrics.Line, bool) {
	v := p.lyrics.Get()
	return v.lines, v.loaded
}

func (p scopedPlayback) Stream() *pluginapi.Stream { return p.stream.Get() }
func (p scopedPlayback) Radio() string             { return p.radio.Get() }

func (p scopedPlayback) PositionRevision() uint64 { return p.positionRevision.Get() }

func (p scopedPlayback) Position() time.Duration {
	if !p.playing.Get() {
		p.pausedPosition.Get()
	}
	return p.PlaybackControls.Position()
}

func (p scopedPlayback) change(fn func()) {
	if allowedWrite(p.write) {
		fn()
	}
}

func (p scopedPlayback) LoadingText() string          { return p.status.Get().LoadingText }
func (p scopedPlayback) Loading() bool                { return p.status.Get().Loading }
func (p scopedPlayback) Ready() bool                  { return p.status.Get().Ready }
func (p scopedPlayback) Shuffle() bool                { return p.status.Get().Shuffle }
func (p scopedPlayback) Repeat() pluginapi.RepeatMode { return p.status.Get().Repeat }
func (p scopedPlayback) Duration() time.Duration      { return p.status.Get().Duration }
func (p scopedPlayback) Err() string                  { return p.status.Get().Error }
func (p scopedPlayback) TogglePlay()                  { p.change(p.PlaybackControls.TogglePlay) }
func (p scopedPlayback) Prev()                        { p.change(p.PlaybackControls.Prev) }
func (p scopedPlayback) Next()                        { p.change(p.PlaybackControls.Next) }
func (p scopedPlayback) ToggleShuffle()               { p.change(p.PlaybackControls.ToggleShuffle) }
func (p scopedPlayback) CycleRepeat()                 { p.change(p.PlaybackControls.CycleRepeat) }
func (p scopedPlayback) EndRadio()                    { p.change(p.PlaybackControls.EndRadio) }
func (p scopedPlayback) Seek(pos time.Duration) {
	p.change(func() { p.PlaybackControls.Seek(pos) })
}
func (p scopedPlayback) Jump(i int) { p.change(func() { p.PlaybackControls.Jump(i) }) }

func (h platformHost) Volume() float64 {
	if h.a.playbackVolume == nil {
		h.a.playbackVolume = ui.NewSignal(h.a.volume)
	}
	return h.a.playbackVolume.Get()
}

func (h platformHost) SetVolume(volume float64) {
	if !h.canWrite() {
		return
	}
	h.a.volume = volume
	h.a.pl.SetVolume(volume)
	h.a.redraw()
}

func (h platformHost) Presentation() pluginapi.Presentation {
	s := h.a.settings
	return pluginapi.Presentation{
		Smoke: s.Smoke, Fog: s.Fog, LyricsStage: s.LyricsStage,
		StageStyle: s.StageStyle, StageSparks: s.StageSparks,
	}
}

func (h platformHost) SetLyricsPresentation(stage bool, style string, sparks bool) {
	if !h.canWrite() {
		return
	}
	s := &h.a.settings
	s.LyricsStage, s.StageStyle, s.StageSparks = stage, style, sparks
	_ = s.save()
}

func (h platformHost) DecodedArtwork(url string, size int, blurred bool) pluginapi.DecodedArtwork {
	if h.a.art == nil {
		return nil
	}
	if art := h.cachedArtwork(url, size, blurred); art != nil {
		return art
	}
	return nil
}

func (h platformHost) DecodedArtworkView(raw string, size int, blurred bool) func() pluginapi.DecodedArtwork {
	return h.decodedArtworkView(raw, size, blurred, artwork.WindowVisible())
}

func (h platformHost) DecodedArtworkInView(raw string, size int, blurred bool, anchor ui.Element) func() pluginapi.DecodedArtwork {
	return h.decodedArtworkView(raw, size, blurred, artwork.Visible(anchor))
}

func (h platformHost) decodedArtworkView(raw string, size int, blurred bool, visible func() bool) func() pluginapi.DecodedArtwork {
	if h.a == nil || h.a.art == nil {
		return func() pluginapi.DecodedArtwork { return nil }
	}
	key, url := h.artworkKeys(raw, size)
	read := h.a.art.WatchArtworkVisible(key, url, size, blurred, visible)
	return func() pluginapi.DecodedArtwork {
		if art := read(); art != nil {
			return art
		}
		return nil
	}
}

func (h platformHost) SetMainWindowButtonsTheme(theme mygo.ThemeSource) {
	if !h.canWrite() {
		return
	}
	if win := h.a.win; win != nil {
		win.SetWindowButtonsTheme(theme)
	}
}

func (h platformHost) DesktopLyricsVisible() bool {
	return h.a.desktopLyrics.Visible()
}

func (h platformHost) ToggleDesktopLyrics() {
	if !h.canWrite() {
		return
	}
	h.a.desktopLyrics.Toggle()
	h.a.redraw()
}

func (h platformHost) DesktopLyricsLocked() bool {
	return h.a.localDesktopLyrics().State().Locked
}

func (h platformHost) ToggleDesktopLyricsLock() {
	if !h.canWrite() {
		return
	}
	h.a.localDesktopLyrics().ToggleLock()
	h.a.redraw()
}

func (h platformHost) DesktopLyricsView() pluginapi.DesktopLyricsState {
	state := h.a.localDesktopLyrics().View()
	prefs := h.DesktopSettingsView()
	state.CustomColor, state.FontFamily = prefs.DesktopLyricsColor, prefs.LyricsFontFamily
	return state
}

func (h platformHost) DesktopLyricsState() pluginapi.DesktopLyricsState {
	state := h.a.localDesktopLyrics().State()
	state.CustomColor = h.a.settings.DesktopLyricsColor
	state.FontFamily = h.a.settings.LyricsFontFamily
	return state
}

func (h platformHost) SetDesktopLyricsStyle(translation bool, size float32, color int) {
	if !h.canWrite() {
		return
	}
	h.a.localDesktopLyrics().SetStyle(translation, size, color)
}

func (h platformHost) HideDesktopLyrics() {
	if !h.canWrite() {
		return
	}
	h.a.desktopLyrics.Hide()
}

func (h platformHost) CastingView() pluginapi.CastingState {
	if h.a.castingView == nil {
		h.a.castingView = ui.NewSignalFunc(h.castingState(), func(a, b pluginapi.CastingState) bool { return reflect.DeepEqual(a, b) })
	}
	return h.a.castingView.Get()
}

func (h platformHost) Casting() pluginapi.CastingState { return h.castingState() }

func (h platformHost) castingState() pluginapi.CastingState {
	pl := h.a.pl
	if pl == nil || pl.DLNA() == nil {
		return pluginapi.CastingState{}
	}
	ctrl := pl.DLNA()
	scan, output := h.a.desktopTasks.latest[protocol.TaskCastingScan], h.a.desktopTasks.latest[protocol.TaskCastingOutput]
	state := pluginapi.CastingState{
		Available: true, Sending: pl.IsCasting(), Scanning: scan.Running(), ScanTask: scan, OutputTask: output,
	}
	for _, device := range ctrl.Devices() {
		state.Devices = append(state.Devices, pluginapi.CastingDevice{ID: device.ID, Name: device.FriendlyName})
	}
	if device := ctrl.ActiveDevice(); device != nil {
		state.Active = &pluginapi.CastingDevice{ID: device.ID, Name: device.FriendlyName}
	}
	return state
}

func (h platformHost) ScanCastingDevices() {
	if !h.canWrite() {
		return
	}
	if _, err := h.a.scanDLNADevices(); err != nil {
		h.Toast(err.Error())
	}
}
func (h platformHost) SwitchPlaybackOutput(id string) {
	if !h.canWrite() {
		return
	}
	if _, err := h.a.switchPlaybackOutput(id); err != nil {
		h.Toast(err.Error())
	}
}
func (h platformHost) EqualizerAvailable() bool {
	if h.a.eqView == nil {
		h.a.eqView = ui.NewSignal(h.a.eqAvailable())
	}
	return h.a.eqView.Get()
}

func (h platformHost) EqualizerSettings() eq.Settings {
	s := h.a.settings.EQ
	s.Bands = slices.Clone(s.Bands)
	return s
}

func (h platformHost) ApplyEqualizer(s eq.Settings) {
	if !h.canWrite() {
		return
	}
	s.Bands = slices.Clone(s.Bands)
	h.a.settings.EQ = s
	h.a.syncMPVSettings()
	h.a.redraw()
}

// playbackContinuity gives one activation access to the playback session.
type playbackContinuity struct {
	a   *app
	ctx context.Context
}

func (p playbackContinuity) active() bool {
	return p.a != nil && p.a.pl != nil && p.ctx != nil &&
		p.ctx == p.a.platformContext && p.ctx.Err() == nil
}

func (p playbackContinuity) ownsTracks(tracks []pluginapi.Track) bool {
	return p.a.ownsTracksFor(p.a.platformID, tracks)
}

func (p playbackContinuity) Restore(s pluginapi.PlaybackSession) {
	if p.active() && p.ownsTracks(s.Queue) {
		p.a.pl.Restore(s)
	}
}
func (p playbackContinuity) RadioFrom(name string, tracks []pluginapi.Track, feed pluginapi.QueueFeed) {
	if p.active() && p.ownsTracks(tracks) {
		p.a.pl.RadioFrom(name, tracks, scopedQueueFeed(p.ctx, p.active, p.ownsTracks, feed))
	}
}
func (p playbackContinuity) AttachRadio(name string, feed pluginapi.QueueFeed) {
	if p.active() {
		p.a.pl.AttachRadio(name, scopedQueueFeed(p.ctx, p.active, p.ownsTracks, feed))
	}
}
func (p playbackContinuity) OpenAudio() (pluginapi.Audio, error) {
	if !p.active() {
		return nil, context.Canceled
	}
	return p.a.pl.OpenAudioFor(p.ctx)
}

var _ pluginapi.PlaybackContinuity = playbackContinuity{}

func (h platformHost) AudioPreferencesChanged(_ pluginapi.AudioPreferences) {
	if h.canWrite() && h.a.pl != nil {
		h.a.pl.RefreshAudioPreferences()
	}
}
