package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

// Files stay with this terminal until the whole message has been submitted.
type chatImageDraft struct {
	files   []chatAttachment
	sending bool
}

type chatAttachment struct {
	name       string
	data       []byte
	document   bool
	remotePath string
}

func (a *App) setChatImage(key TermKey, image chatImageDraft) {
	next := maps.Clone(a.chatImages.Get())
	if len(image.files) == 0 {
		delete(next, key)
	} else {
		next[key] = image
	}
	a.chatImages.Set(next)
}

const maxAttachmentBytes = 8 << 20

func readPickedAttachment(f core.File) ([]byte, error) {
	if f.Temporary && f.Path != "" {
		defer os.Remove(f.Path)
	}
	if f.Size > maxAttachmentBytes {
		return nil, errors.New(tr().AgentErrFileTooLarge())
	}
	reader, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxAttachmentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAttachmentBytes {
		return nil, errors.New(tr().AgentErrFileTooLarge())
	}
	return data, nil
}

func (a *App) attachChatImage(key TermKey, name, mediaType string, data []byte) {
	draft := a.chatImages.Get()[key]
	if draft.sending {
		a.notifyToastWithKind(tr().AgentAttachBusy(), toastWarn)
		return
	}
	if len(data) == 0 || len(data) > maxAttachmentBytes {
		a.notifyToastWithKind(tr().AgentAttachEmptyOrLarge(), toastError)
		return
	}
	if name == "" {
		name = "attachment"
		if extensions, _ := mime.ExtensionsByType(mediaType); len(extensions) > 0 {
			name += extensions[0]
		}
	}
	file := chatAttachment{name: filepath.Base(name), data: data, document: !strings.HasPrefix(mediaType, "image/")}
	draft.files = append(slices.Clip(draft.files), file)
	a.setChatImage(key, draft)
}

func (a *App) removeChatAttachment(key TermKey, index int) {
	draft := a.chatImages.Get()[key]
	if draft.sending || index < 0 || index >= len(draft.files) {
		return
	}
	draft.files = slices.Delete(slices.Clone(draft.files), index, index+1)
	a.setChatImage(key, draft)
}

func chatSendError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return tr().AgentSendReceiptTimeout()
	}
	return tr().AgentSendFailed(explain(err))
}

// Keep completed uploads on failure so a retry only transfers the missing files.
func uploadChatFiles(client *hc.Client, addr string, files []chatAttachment) error {
	for i := range files {
		f := &files[i]
		if f.remotePath != "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		result, err := client.PutFile(ctx, addr, f.name, f.data)
		cancel()
		if err != nil {
			return fmt.Errorf("%s%w", tr().AgentUploadNamePrefix(f.name), err)
		}
		if result.Path == "" || result.Bytes != len(f.data) {
			return errors.New(tr().AgentErrUploadReceipt(f.name))
		}
		f.remotePath = result.Path
	}
	return nil
}

// Agents with numbered image markers can confirm each paste independently.
// For other agents send every path with the caption in one message.
func submitChatFiles(client *hc.Client, addr, prompt, kind string, mode chatSubmitMode, files []chatAttachment) (string, int, error) {
	var paths []string
	var message strings.Builder
	message.WriteString(strings.TrimSpace(prompt))
	marker := nativeImageMarker(kind)
	for _, f := range files {
		if !f.document && marker != "" && (len(files) == 1 || kind == "claude" || kind == "codex") {
			paths = append(paths, f.remotePath)
			continue
		}
		if message.Len() > 0 {
			message.WriteString("\n\n")
		}
		// The agent reads this line, and the person sees it in the conversation: it is written in
		// their language, like everything else they send.
		if f.document {
			message.WriteString(tr().AgentReadAttachedFile(strconv.Quote(f.remotePath)))
		} else {
			message.WriteString(tr().AgentReadAttachedImage(strconv.Quote(f.remotePath)))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	text := message.String()
	if len(paths) == 0 {
		return text, 0, submitChat(ctx, client, addr, text, kind, mode)
	}
	native, err := submitChatImages(ctx, client, addr, paths, text, kind, mode)
	if err != nil {
		return "", 0, err
	}
	if !native {
		return strings.TrimSpace(paths[0] + "\n" + text), 0, nil
	}
	return text, len(paths), nil
}

func (a *App) sendChatImage(key TermKey, prompt, kind string, mode chatSubmitMode, onSent func(text string, imageCount int)) {
	draft := a.chatImages.Get()[key]
	if len(draft.files) == 0 || draft.sending {
		return
	}
	client, addr, _ := a.ResolveTransport(key)
	if client == nil {
		a.notifyToastWithKind(tr().AgentOfflineDraftKept(), toastWarn)
		return
	}
	if !a.beginChatSending(key) {
		a.notifyToastWithKind(errChatSendInFlight.Error(), toastWarn)
		return
	}
	draft.sending = true
	a.setChatImage(key, draft)
	// The UI still reads the draft's previews while the worker updates paths.
	files := slices.Clone(draft.files)
	go func() {
		var message, problem string
		var count int
		if err := uploadChatFiles(client, addr, files); err != nil {
			problem = tr().AgentUploadFailed(explain(err))

		} else {
			message, count, err = submitChatFiles(client, addr, prompt, kind, mode, files)
			if err != nil {
				problem = chatSendError(err)
			}
		}
		a.post(func() {
			a.endChatSending(key)
			if problem != "" {
				a.setChatImage(key, chatImageDraft{files: files})
				a.notifyToastWithKind(problem, toastError)
				return
			}
			a.setChatImage(key, chatImageDraft{})
			onSent(message, count)
		})
	}()
}
