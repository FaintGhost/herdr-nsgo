package main

import (
	"encoding/base64"
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

// ChatImage is a picture in the conversation: the bytes when the transcript carries them, the
// file on the agent's machine when it names one, or both.
type ChatImage struct {
	Path string `json:"path,omitempty"`
	MIME string `json:"mime,omitempty"`
	// Data is never kept in a snapshot: a picture can be megabytes. The next read of the transcript
	// brings it back; a picture with a Path is fetched from the machine instead.
	Data []byte `json:"-"`
}

// maxInlineImageBytes bounds a picture kept from a transcript line.
const maxInlineImageBytes = 6 << 20

// inlineImages decodes the pictures a message's content array carries: Claude's image blocks
// ({"type":"image","source":{"type":"base64",…}}) and Codex's input_image data URLs. A picture
// whose bytes were dropped from an oversized line is skipped.
func inlineImages(raw json.RawMessage) []ChatImage {
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var blocks []struct {
		Type   string `json:"type"`
		Source struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
		} `json:"source"`
		ImageURL json.RawMessage `json:"image_url"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var out []ChatImage
	for _, b := range blocks {
		switch b.Type {
		case "image":
			if b.Source.Type == "base64" {
				if data := decodeImageBase64(b.Source.Data); data != nil {
					out = append(out, ChatImage{MIME: b.Source.MediaType, Data: data})
				}
			}
		case "input_image":
			url := ""
			if json.Unmarshal(b.ImageURL, &url) != nil {
				var obj struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(b.ImageURL, &obj)
				url = obj.URL
			}
			if mime, data, ok := decodeDataURL(url); ok {
				out = append(out, ChatImage{MIME: mime, Data: data})
			}
		}
	}
	return out
}

func decodeImageBase64(s string) []byte {
	if s == "" || len(s) > maxInlineImageBytes*4/3+4 || strings.HasPrefix(s, "[") {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}

func decodeDataURL(u string) (mime string, data []byte, ok bool) {
	rest, found := strings.CutPrefix(u, "data:")
	if !found {
		return "", nil, false
	}
	meta, payload, found := strings.Cut(rest, ",")
	if !found || !strings.HasSuffix(meta, ";base64") {
		return "", nil, false
	}
	data = decodeImageBase64(payload)
	return strings.TrimSuffix(meta, ";base64"), data, data != nil
}

var (
	// reAttachedImageLine is the line the app writes after an uploaded picture's path, in either language.
	reAttachedImageLine = regexp.MustCompile(`(?m)^[ \t]*(?:请读取附图文件|Please read the attached image file) "((?:[^"\\]|\\.)+)"[。.]?[ \t]*$`)
	reImageSourcePath   = regexp.MustCompile(`^\s*\[Image: source: ([^\]\n]+)\]\s*$`)
)

// attachedImagePaths lists the uploaded pictures the app's own lines in text name.
func attachedImagePaths(text string) []string {
	var out []string
	for _, m := range reAttachedImageLine.FindAllStringSubmatch(text, -1) {
		var p string
		if json.Unmarshal([]byte(`"`+m[1]+`"`), &p) == nil && p != "" {
			out = append(out, p)
		}
	}
	return out
}

// mergeImages pairs pictures with paths in order: the n-th picture the transcript carries is the
// n-th file named for it. Paths named twice (Claude's source note and the app's line) count once.
func mergeImages(inline []ChatImage, paths []string) []ChatImage {
	var uniq []string
	seen := map[string]bool{}
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" && isImagePath(p) && !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	n := max(len(inline), len(uniq))
	if n == 0 {
		return nil
	}
	out := make([]ChatImage, n)
	for i := range n {
		if i < len(inline) {
			out[i] = inline[i]
		}
		if i < len(uniq) {
			out[i].Path = uniq[i]
		}
	}
	return out
}

func isImagePath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".bmp":
		return true
	}
	return false
}

// userTextBesideImages is what a user bubble shows next to its pictures: without the image
// placeholders and the app's own lines naming the uploaded files.
func userTextBesideImages(text string) string {
	t := reAttachedImageLine.ReplaceAllString(text, "")
	t = strings.ReplaceAll(t, "[图片附件]", "")
	return strings.TrimSpace(reExtraBlankLines.ReplaceAllString(t, "\n\n"))
}

// toolImages are the pictures a tool call shows: what its result carried, or the image file a
// read of one names.
func toolImages(tc ChatToolCall) []ChatImage {
	file := ""
	if isImageReadTool(tc.Name) {
		if p := toolImageFile(tc); isImagePath(p) {
			file = p
		}
	}
	if len(tc.Images) > 0 {
		if len(tc.Images) == 1 && tc.Images[0].Path == "" && file != "" {
			img := tc.Images[0]
			img.Path = file
			return []ChatImage{img}
		}
		return tc.Images
	}
	if tc.HasResult && !tc.IsError && file != "" {
		return []ChatImage{{Path: file}}
	}
	return nil
}

// toolImageFile is the full path a read step names, from its input: the row's Target is often
// shortened to the file's name.
func toolImageFile(tc ChatToolCall) string {
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
	}
	for _, raw := range []string{tc.RawInput, tc.InputSummary} {
		if raw == "" || json.Unmarshal([]byte(raw), &in) != nil {
			continue
		}
		for _, p := range []string{in.FilePath, in.Path} {
			if strings.HasPrefix(p, "/") {
				return p
			}
		}
	}
	if strings.HasPrefix(tc.Target, "/") {
		return tc.Target
	}
	return ""
}

func isImageReadTool(name string) bool {
	switch name {
	case "Read", "read", "view_image", "ViewImage":
		return true
	}
	return false
}
