package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/output"
	"github.com/spf13/cobra"
)

var assetUpload = struct {
	account, mediaType, title, introduction string
}{}

var assetUploadCmd = writeCommand(&cobra.Command{
	Use:   "upload <file>",
	Short: "Upload permanent voice, video, or thumbnail material",
	Long: "Upload permanent voice (2 MiB; at most 60 seconds), video (10 MiB), or JPEG thumbnail (64 KiB) material. " +
		"WeChat checks voice duration and account permissions. For permanent images, use image upload --type material.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		mediaType := strings.ToLower(strings.TrimSpace(assetUpload.mediaType))
		var maxBytes int64
		switch mediaType {
		case "voice":
			maxBytes = 2 << 20
		case "video":
			maxBytes = 10 << 20
		case "thumb":
			maxBytes = 64 << 10
		default:
			return fail(ExitBadArgs, output.ErrValidation,
				"--type must be voice, video, or thumb; use image upload --type material for images", false)
		}
		if mediaType != "video" && (cmd.Flags().Changed("title") || cmd.Flags().Changed("introduction")) {
			return fail(ExitBadArgs, output.ErrValidation, "--title and --introduction require --type video", false)
		}
		path, err := filepath.Abs(args[0])
		if err != nil {
			return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
		}
		filename := filepath.Base(path)
		if strings.IndexFunc(filename, unicode.IsControl) >= 0 {
			return fail(ExitBadArgs, output.ErrValidation, "media filename must not contain control characters", false)
		}
		data, contentType, err := readPermanentMedia(path, mediaType, maxBytes)
		if err != nil {
			return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
		}
		cfg, account, err := resolveAccount(assetUpload.account)
		if err != nil {
			return fail(ExitBadArgs, output.ErrConfig, err.Error(), false)
		}
		description := mpapi.PermanentVideoDescription{
			Title:        strings.TrimSpace(assetUpload.title),
			Introduction: strings.TrimSpace(assetUpload.introduction),
		}
		preview := map[string]any{
			"account": account.Alias, "path": path, "type": mediaType,
			"bytes": len(data), "content_type": contentType, "sha256": sha256Bytes(data),
		}
		if mediaType == "video" {
			preview["description"] = description
		}
		payload := map[string]any{
			"preview":     preview,
			"target_hash": sha256Bytes([]byte(account.AppID + "\x00" + cfg.APIBase)),
		}
		ok, err := confirmWrite("asset.upload", payload, preview)
		if err != nil || !ok {
			return err
		}
		token, err := accessTokenFor(cfg, account)
		if err != nil {
			return handleError(err)
		}
		client, err := apiClientFor(cfg, account)
		if err != nil {
			return handleError(err)
		}
		res, err := client.UploadPermanentMediaBytes(apiCtx(), token, data, filename, contentType, mediaType, description)
		if errors.Is(err, mpapi.ErrIncompleteUploadResponse) {
			return fail(0, output.ErrIntegrity, err.Error(), false)
		}
		if err != nil {
			return handleError(err)
		}
		result := map[string]any{"account": account.Alias, "type": mediaType, "media_id": res.MediaID}
		if res.URL != "" {
			result["url"] = res.URL
		}
		return printData(result)
	},
}, "medium", "Adds a permanent material to the configured WeChat account.")

func init() {
	assetUploadCmd.Flags().StringVar(&assetUpload.account, "account", "", "Account alias; defaults to configured default")
	assetUploadCmd.Flags().StringVar(&assetUpload.mediaType, "type", "", "Required permanent material type: voice|video|thumb")
	assetUploadCmd.Flags().StringVar(&assetUpload.title, "title", "", "Optional video title")
	assetUploadCmd.Flags().StringVar(&assetUpload.introduction, "introduction", "", "Optional video introduction")
	assetCmd.AddCommand(assetUploadCmd)
}

func readPermanentMedia(path, mediaType string, maxBytes int64) ([]byte, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read media file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("media path must be a regular file")
	}
	if info.Size() > maxBytes {
		return nil, "", fmt.Errorf("%s exceeds the %d-byte upload limit", mediaType, maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("cannot open media file: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("cannot read media file: %w", err)
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("%s media file must contain 1 to %d bytes", mediaType, maxBytes)
	}
	ext := strings.ToLower(filepath.Ext(path))
	contentType := permanentMediaContentType(mediaType, ext, data)
	if contentType == "" {
		return nil, "", fmt.Errorf("unsupported or inconsistent %s file format (extension %q)", mediaType, ext)
	}
	return data, contentType, nil
}

// These are preflight format checks, not full media decoding. WeChat remains
// responsible for decoding and duration, especially for variable-bit-rate voice.
func permanentMediaContentType(mediaType, ext string, data []byte) string {
	switch mediaType {
	case "thumb":
		if (ext == ".jpg" || ext == ".jpeg") && bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) {
			return "image/jpeg"
		}
	case "video":
		if ext == ".mp4" && len(data) >= 16 && bytes.Equal(data[4:8], []byte("ftyp")) {
			return "video/mp4"
		}
	case "voice":
		switch ext {
		case ".mp3":
			if bytes.HasPrefix(data, []byte("ID3")) ||
				(len(data) >= 4 && data[0] == 0xff && data[1]&0xe0 == 0xe0 && data[1]&0x06 != 0) {
				return "audio/mpeg"
			}
		case ".wav":
			if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
				return "audio/wav"
			}
		case ".amr":
			if bytes.HasPrefix(data, []byte("#!AMR\n")) || bytes.HasPrefix(data, []byte("#!AMR-WB\n")) {
				return "audio/amr"
			}
		case ".wma":
			if bytes.HasPrefix(data, []byte{0x30, 0x26, 0xb2, 0x75, 0x8e, 0x66, 0xcf, 0x11, 0xa6, 0xd9, 0x00, 0xaa, 0x00, 0x62, 0xce, 0x6c}) {
				return "audio/x-ms-wma"
			}
		}
	}
	return ""
}
