package cmd

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"image/png"
	"mime"
	"net/http"
	"os"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/output"
	"github.com/spf13/cobra"
)

// Inline output is bounded because base64 expands the result before the
// gateway and client receive it. File output remains available for larger media.
const maxInlineMCPMediaBytes = 4 << 20

func addMCPMediaFlags(cmd *cobra.Command, includeImage bool) {
	if includeImage {
		cmd.Flags().Bool("mcp-image", false, "Return supported image bytes as a native MCP image block (JSON mode, no --output)")
	}
	cmd.Flags().Bool("mcp-audio", false, "Return supported audio bytes as a native MCP audio block (JSON mode, no --output)")
}

func requestedMCPMedia(cmd *cobra.Command, outputPath string) (string, error) {
	image, _ := cmd.Flags().GetBool("mcp-image")
	audio, _ := cmd.Flags().GetBool("mcp-audio")
	switch {
	case image && audio:
		return "", fail(ExitBadArgs, output.ErrValidation, "--mcp-image and --mcp-audio cannot be used together", false)
	case !image && !audio:
		return "", nil
	case !jsonMode || outputPath != "":
		return "", fail(ExitBadArgs, output.ErrValidation, "native MCP media requires JSON mode and no --output", false)
	case image:
		return "image", nil
	default:
		return "audio", nil
	}
}

// inlineMCPMediaType requires a supported response MIME and matching payload.
// WeChat may omit the header for PNG/JPEG material; in this narrow case check
// the image signature and configuration from the response bytes. Explicit
// generic/unsupported MIME values, conflicting types, and audio remain strict.
func inlineMCPMediaType(kind, header string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	if kind == "image" && header == "" {
		switch http.DetectContentType(data) {
		case "image/png":
			if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				return "image/png"
			}
		case "image/jpeg":
			if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				return "image/jpeg"
			}
		}
		return ""
	}
	typ, _, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	switch kind {
	case "image":
		switch typ {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			if http.DetectContentType(data) == typ {
				return typ
			}
		}
	case "audio":
		switch typ {
		case "audio/wav", "audio/wave", "audio/x-wav", "audio/vnd.wave":
			if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
				return "audio/wav"
			}
		case "audio/mpeg":
			if hasMPEGAudioFrame(data) {
				return typ
			}
		case "audio/amr":
			if len(data) > len("#!AMR\n") && bytes.HasPrefix(data, []byte("#!AMR\n")) {
				return typ
			}
		}
	}
	return ""
}

func hasMPEGAudioFrame(data []byte) bool {
	// ID3 is metadata, not an audio frame. Advance past a well-formed
	// leading tag, then check for an MPEG audio header at the frame boundary.
	if bytes.HasPrefix(data, []byte("ID3")) {
		if len(data) < 10 || data[6]|data[7]|data[8]|data[9] >= 0x80 {
			return false
		}
		size := int(data[6])<<21 | int(data[7])<<14 | int(data[8])<<7 | int(data[9])
		offset := 10 + size
		if data[3] == 4 && data[5]&0x10 != 0 {
			offset += 10 // ID3v2.4 footer
		}
		if offset >= len(data) {
			return false
		}
		data = data[offset:]
	}
	if len(data) < 4 || data[0] != 0xff || data[1]&0xe0 != 0xe0 {
		return false
	}
	version := data[1] >> 3 & 3
	layer := data[1] >> 1 & 3
	bitrate := data[2] >> 4
	sampleRate := data[2] >> 2 & 3
	return version != 1 && layer != 0 && bitrate != 0 && bitrate != 15 && sampleRate != 3
}

func emitMCPMedia(accountAlias, mediaID, kind string, res *mpapi.MediaDownloadResponse) error {
	if res.JSON != nil {
		return fail(ExitBadArgs, output.ErrValidation, "upstream returned metadata rather than binary media; remove the MCP media flag to read metadata", false)
	}
	if len(res.Content) > maxInlineMCPMediaBytes {
		return fail(ExitBadArgs, output.ErrValidation, "media exceeds the 4 MiB inline MCP limit; remove the MCP media flag and pass --output", false)
	}
	typ := inlineMCPMediaType(kind, res.ContentType, res.Content)
	if typ == "" {
		return fail(ExitBadArgs, output.ErrValidation, "media is not a supported "+kind+" payload; remove the MCP media flag and pass --output", false)
	}
	envelope := map[string]any{
		"isMcpEnvelope": true,
		"result": map[string]any{
			"content": []any{map[string]any{
				"type":     kind,
				"mimeType": typ,
				"data":     base64.StdEncoding.EncodeToString(res.Content),
			}},
			"structuredContent": markUntrusted(map[string]any{
				"account":      accountAlias,
				"media_id":     mediaID,
				"bytes":        len(res.Content),
				"content_type": typ,
				"filename":     res.FileName,
			}, "filename"),
		},
	}
	if output.Compact {
		return json.NewEncoder(os.Stdout).Encode(envelope)
	}
	encoded, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return handleError(err)
	}
	_, err = fmt.Fprintln(os.Stdout, string(encoded))
	return err
}
