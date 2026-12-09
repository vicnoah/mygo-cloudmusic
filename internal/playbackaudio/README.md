# Built-in audio output

On Windows (amd64 and arm64), this package uses the streaming player, mixer,
and WASAPI output from MyGo v1.0.0-beta.8 under the [included MIT license](../../resources/windows/MyGo-LICENSE.txt).
Decoders still use the upstream `audio.Decoder` interface. Other targets use
the upstream player through `upstream.go`.

The Windows output registers its locked OS thread with MMCSS while the device
is open. The render loop writes each mixed batch without first calling
`runtime.Gosched`. WASAPI already waits on an event when its buffer is full.
When updating MyGo, check whether upstream has these changes so this copy can
be removed.
