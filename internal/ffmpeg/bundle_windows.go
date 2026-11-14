//go:build windows && amd64 && ffmpeg_bundle

package ffmpeg

import _ "embed"

//go:embed payload/windows-amd64.zip
var payload []byte
