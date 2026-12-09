//go:build !windows || (!amd64 && !arm64)

package playbackaudio

import "github.com/egoist/mygo/audio"

type Player = audio.Player

const LatencyPlayback = audio.LatencyPlayback

func NewPlayer(d audio.Decoder) *Player { return audio.NewPlayer(d) }

func SetLatency(latency audio.Latency) { audio.SetLatency(latency) }
