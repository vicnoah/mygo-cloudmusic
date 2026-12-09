package mpv

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	eqpkg "github.com/waygu-music-plugin/sdk/pluginapi/eq"
)

// AudioDevice describes an audio output device enumerated by MPV.
type AudioDevice struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

var (
	devsMu       sync.Mutex
	cachedDevs   []AudioDevice
	devsCachedAt time.Time
)

// AudioDevices returns the cached or probed list of audio devices.
func AudioDevices() []AudioDevice {
	devsMu.Lock()
	defer devsMu.Unlock()
	if time.Since(devsCachedAt) < 5*time.Second && cachedDevs != nil {
		return cachedDevs
	}
	if !Ready() {
		return cachedDevs
	}
	inst, err := NewInstance(map[string]string{"ao": "null"})
	if err != nil {
		return cachedDevs
	}
	defer inst.Close()
	raw := inst.GetProperty("audio-device-list")
	if raw != "" {
		var list []AudioDevice
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			cachedDevs = list
			devsCachedAt = time.Now()
		}
	}
	return cachedDevs
}

// Config holds user choices for MPV audio playback.
type Config struct {
	// Exclusive enables bit-perfect exclusive mode (e.g. WASAPI exclusive on Windows).
	Exclusive bool
	// ReplayGain sets audio volume normalization ("no", "album", "track").
	ReplayGain string
	// AudioDevice specifies output audio device, or "" for default.
	AudioDevice string
	// Gapless enables gapless playback for consecutive tracks.
	Gapless bool
	// Equalizer settings
	EqualizerEnabled bool
	EqualizerType    string
	EqualizerPreamp  float64
	EqualizerBands   []float64
	// NullAO uses a dummy null audio output (for testing/headless environments).
	NullAO bool
}

// Engine wraps an active MPV instance to drive audio playback.
type Engine struct {
	mu     sync.RWMutex
	inst   *Instance
	cfg    Config
	closed bool

	onEndFile         func(int64, EndFileReason)
	onPlaybackRestart func(int64)

	playing   bool
	position  time.Duration
	duration  time.Duration
	volume    float64
	eqEnabled bool
	eqType    string
	eqPreamp  float64
	eqBands   []float64
}

// NewEngine creates and configures a high-quality audio playback engine.
func NewEngine(cfg Config) (*Engine, error) {
	// weak keeps files of the same format gapless, and reopens the device
	// when the format changes, rather than resampling them to the first
	// file's rate as yes does. Off has to be said: MPV defaults to weak.
	gapless := "no"
	if cfg.Gapless {
		gapless = "weak"
	}
	opts := map[string]string{
		"stream-lavf-o":  "seekable=1,reconnect=1,reconnect_streamed=1,reconnect_delay_max=5",
		"force-seekable": "yes",
		"gapless-audio":  gapless,
	}
	if cfg.NullAO {
		opts["ao"] = "null"
	}
	if cfg.Exclusive {
		opts["audio-exclusive"] = "yes"
	}
	if cfg.AudioDevice != "" {
		opts["audio-device"] = cfg.AudioDevice
	}
	inst, err := NewInstance(opts)
	if err != nil {
		return nil, err
	}

	// Apply audiophile options
	if cfg.ReplayGain != "" && cfg.ReplayGain != "no" {
		inst.SetProperty("replaygain", cfg.ReplayGain)
		inst.SetProperty("replaygain-clip", "yes")
	}
	if cfg.AudioDevice != "" {
		inst.SetProperty("audio-device", cfg.AudioDevice)
	}

	e := &Engine{
		inst:      inst,
		cfg:       cfg,
		volume:    0.8,
		eqEnabled: cfg.EqualizerEnabled,
		eqType:    cfg.EqualizerType,
		eqPreamp:  cfg.EqualizerPreamp,
		eqBands:   cfg.EqualizerBands,
	}

	// Apply initial equalizer filters if enabled
	e.applyAudioFiltersLocked()

	// Set initial volume
	inst.SetProperty("volume", fmt.Sprintf("%.1f", e.volume*100))

	go e.runEvents()

	return e, nil
}

// Play loads and starts playing a stream or local file.
func (e *Engine) Play(sourceURL string, headers map[string]string, startPos time.Duration) error {
	_, err := e.PlayEntry(sourceURL, headers, startPos, nil)
	return err
}

// PlayEntry replaces the playlist and returns the native ID of the loaded file.
func (e *Engine) PlayEntry(sourceURL string, headers map[string]string, startPos time.Duration, options []string) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed || e.inst == nil {
		return 0, fmt.Errorf("mpv: engine closed")
	}

	// Set HTTP request headers if any
	if len(headers) > 0 {
		var hList []string
		for k, v := range headers {
			hList = append(hList, fmt.Sprintf("%s: %s", k, v))
		}
		e.inst.SetProperty("http-header-fields", strings.Join(hList, ", "))
	}

	if startPos > 0 {
		options = append(slices.Clone(options), fmt.Sprintf("start=%.3f", startPos.Seconds()))
	}
	code := e.loadFile(sourceURL, "replace", options)
	if code < 0 {
		return 0, fmt.Errorf("mpv: loadfile failed with error %d", code)
	}

	e.position = startPos
	e.duration = 0

	e.inst.SetProperty("pause", "no")
	e.playing = true
	return e.entryID(0), nil
}

// Pause pauses playback.
func (e *Engine) Pause() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil {
		e.inst.SetProperty("pause", "yes")
		// Exclusive holds the audio device. Let another app have it while
		// paused; Resume takes it back.
		if e.cfg.Exclusive {
			e.inst.SetProperty("audio-exclusive", "no")
		}
		e.playing = false
	}
}

// Resume unpauses playback.
func (e *Engine) Resume() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil {
		if e.cfg.Exclusive {
			e.inst.SetProperty("audio-exclusive", "yes")
		}
		e.inst.SetProperty("pause", "no")
		e.playing = true
	}
}

// Playing reports whether the engine is currently playing.
func (e *Engine) Playing() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.playing
}

// Seek seeks to a target position.
func (e *Engine) Seek(pos time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil {
		e.inst.Command([]string{"seek", fmt.Sprintf("%.3f", pos.Seconds()), "absolute+exact"})
		e.position = pos
	}
}

// Position returns current playback position.
func (e *Engine) Position() time.Duration {
	e.mu.RLock()
	inst := e.inst
	cached := e.position
	e.mu.RUnlock()

	if inst == nil {
		return cached
	}
	s := inst.GetProperty("time-pos")
	if s == "" {
		return cached
	}
	pos := parseSecs(s)
	if pos > 0 {
		e.mu.Lock()
		e.position = pos
		e.mu.Unlock()
	}
	return pos
}

// Duration returns total length of current track.
func (e *Engine) Duration() time.Duration {
	e.mu.RLock()
	inst := e.inst
	cached := e.duration
	e.mu.RUnlock()

	if inst == nil {
		return cached
	}
	s := inst.GetProperty("duration")
	if s == "" {
		return cached
	}
	d := parseSecs(s)
	if d > 0 {
		e.mu.Lock()
		e.duration = d
		e.mu.Unlock()
	}
	return d
}

// Volume returns the current volume between 0 and 1.
func (e *Engine) Volume() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.volume
}

// SetVolume sets the volume between 0 and 1.
func (e *Engine) SetVolume(vol float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.volume = vol
	if e.inst != nil {
		e.inst.SetProperty("volume", fmt.Sprintf("%.1f", vol*100))
	}
}

// SetReplayGain configures ReplayGain and the optional service-provided gain.
func (e *Engine) SetReplayGain(mode string, db float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst == nil {
		return
	}
	if mode != "album" && mode != "track" {
		mode = "no"
	}
	e.inst.SetProperty("replaygain", mode)
	e.inst.SetProperty("replaygain-preamp", fmt.Sprintf("%.2f", db))
	e.inst.SetProperty("replaygain-fallback", fmt.Sprintf("%.2f", db))
	e.inst.SetProperty("replaygain-clip", "yes")
}

// SetEqualizer configures and applies the graphic equalizer filter.
func (e *Engine) SetEqualizer(preamp float64, bands []float64, enabled bool, typ string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.eqPreamp = preamp
	e.eqBands = bands
	e.eqEnabled = enabled
	e.eqType = typ
	e.applyAudioFiltersLocked()
}

func (e *Engine) applyAudioFiltersLocked() {
	if e.inst == nil {
		return
	}
	var filters []string
	if e.eqEnabled {
		if f := eqpkg.BuildEqualizerFilter(e.eqPreamp, e.eqBands, e.eqType); f != "" {
			filters = append(filters, f)
		}
	}
	e.inst.SetProperty("af", strings.Join(filters, ","))
}

// OnEndFile reports native file completion with the playlist entry ID, even
// when an event for a previous file arrives after a replacement.
func (e *Engine) OnEndFile(fn func(int64, EndFileReason)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onEndFile = fn
}

// OnPlaybackRestart runs when MPV has loaded audio or settled after a seek.
func (e *Engine) OnPlaybackRestart(fn func(int64)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onPlaybackRestart = fn
}

func (e *Engine) runEvents() {
	var activeEntry int64
	for {
		e.mu.RLock()
		inst := e.inst
		closed := e.closed
		e.mu.RUnlock()

		if closed || inst == nil {
			return
		}

		evID, _, endReason, entry := inst.waitEvent(0.2)
		switch evID {
		case EventShutdown:
			return
		case EventStartFile:
			activeEntry = entry
		case EventEndFile:
			e.mu.RLock()
			onEndFile := e.onEndFile
			e.mu.RUnlock()
			if onEndFile != nil {
				onEndFile(entry, endReason)
			}
		case EventPlaybackRestart:
			e.mu.RLock()
			restart := e.onPlaybackRestart
			e.mu.RUnlock()
			if restart != nil {
				restart(activeEntry)
			}
		}
	}
}

// Append adds a track to the end of MPV's internal playlist for gapless prefetching.
func (e *Engine) Append(sourceURL string) error {
	_, err := e.AppendEntry(sourceURL, nil)
	return err
}

// AppendEntry adds one file and returns its stable native playlist ID.
func (e *Engine) AppendEntry(sourceURL string, options []string) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.inst == nil {
		return 0, fmt.Errorf("mpv: engine closed")
	}
	index, _ := strconv.Atoi(e.inst.GetProperty("playlist-count"))
	if code := e.loadFile(sourceURL, "append", options); code < 0 {
		return 0, fmt.Errorf("mpv: loadfile append failed with code %d", code)
	}
	id := e.entryID(index)
	if id == 0 {
		e.inst.Command([]string{"playlist-clear"})
		return 0, fmt.Errorf("mpv: missing appended playlist entry ID")
	}
	return id, nil
}

func (e *Engine) entryID(index int) int64 {
	id, _ := strconv.ParseInt(e.inst.GetProperty(fmt.Sprintf("playlist/%d/id", index)), 10, 64)
	return id
}

func (e *Engine) loadFile(url, action string, options []string) int {
	args := []string{"loadfile", url, action}
	if len(options) > 0 {
		// MPV 0.38 added an index argument before the per-file options.
		const indexArgumentAPI = 2<<16 | 3
		if mpvLib.clientAPIVersion() >= indexArgumentAPI {
			args = append(args, "-1")
		}
		args = append(args, strings.Join(options, ","))
	}
	return e.inst.Command(args)
}

// RemoveEntry cancels a queued file without interrupting the current one.
func (e *Engine) RemoveEntry(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst == nil || id == 0 {
		return
	}
	count, _ := strconv.Atoi(e.inst.GetProperty("playlist-count"))
	for i := 0; i < count; i++ {
		if e.entryID(i) == id {
			e.inst.Command([]string{"playlist-remove", strconv.Itoa(i)})
			return
		}
	}
}

// SetGapless updates playback when the preference changes on a live engine.
func (e *Engine) SetGapless(enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.Gapless = enabled
	if e.inst != nil {
		value := "no"
		if enabled {
			value = "weak"
		}
		e.inst.SetProperty("gapless-audio", value)
	}
}

// Stop stops playback and clears playlist without destroying the engine.
func (e *Engine) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil && !e.closed {
		e.playing = false
		e.position = 0
		e.duration = 0
		e.inst.Command([]string{"stop"})
	}
}

// Closed reports whether the engine has been shut down.
func (e *Engine) Closed() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.closed || e.inst == nil
}

// SetOption sets an MPV option.
func (e *Engine) SetOption(name, value string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil {
		return e.inst.SetOption(name, value)
	}
	return -1
}

// RequestLogMessages requests MPV log messages as events.
func (e *Engine) RequestLogMessages(minLevel string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inst != nil {
		e.inst.RequestLogMessages(minLevel)
	}
}

// AudioDevices returns the list of audio output devices reported by MPV.
func (e *Engine) AudioDevices() []AudioDevice {
	e.mu.RLock()
	inst := e.inst
	e.mu.RUnlock()
	if inst == nil {
		return AudioDevices()
	}
	devsMu.Lock()
	defer devsMu.Unlock()
	if time.Since(devsCachedAt) < 3*time.Second && cachedDevs != nil {
		return cachedDevs
	}
	raw := inst.GetProperty("audio-device-list")
	if raw != "" {
		var list []AudioDevice
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			cachedDevs = list
			devsCachedAt = time.Now()
			return list
		}
	}
	return cachedDevs
}

// SetAudioDevice dynamically sets the audio output device (e.g. "auto", or device identifier).
func (e *Engine) SetAudioDevice(dev string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.AudioDevice = dev
	if e.inst != nil {
		if dev == "" {
			dev = "auto"
		}
		e.inst.SetProperty("audio-device", dev)
	}
}

// Close terminates the engine.
// GetProperty returns the string value of an MPV property.
func (e *Engine) GetProperty(prop string) string {
	e.mu.RLock()
	inst := e.inst
	e.mu.RUnlock()
	if inst == nil {
		return ""
	}
	return inst.GetProperty(prop)
}

func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	inst := e.inst
	e.inst = nil
	e.mu.Unlock()

	if inst != nil {
		inst.Close()
	}
}
