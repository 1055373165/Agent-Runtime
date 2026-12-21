package contexteng

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	"anvil.dev/anvil/internal/domain"
)

const maxImageAttachmentBytes = 10 * 1024 * 1024

func LoadImageAttachments(attachments []domain.Attachment) []domain.ImageAttachment {
	var out []domain.ImageAttachment
	for _, att := range attachments {
		if !strings.EqualFold(strings.TrimSpace(att.Kind), "image") {
			continue
		}
		loc := strings.TrimSpace(att.Location)
		if loc == "" {
			continue
		}
		mediaType := detectImageMediaType(loc)
		if mediaType == "" {
			continue
		}
		info, err := os.Stat(loc)
		if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxImageAttachmentBytes {
			continue
		}
		raw, err := os.ReadFile(loc)
		if err != nil {
			continue
		}
		out = append(out, domain.ImageAttachment{
			MediaType:  mediaType,
			Base64Data: base64.StdEncoding.EncodeToString(raw),
			SourcePath: loc,
		})
	}
	return out
}

func detectImageMediaType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return ""
	}
}
