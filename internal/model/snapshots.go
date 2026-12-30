package model

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gohand/internal/files"
)

// Only the formats GoHand prepares are eligible. In particular, history and
// exports must never resolve paths or remote URLs supplied in a message.
func IsAttachment(ref string) bool {
	if hash, ok := snapshotHash(ref); ok {
		return digestName.MatchString(hash)
	}
	return strings.HasPrefix(ref, "data:image/") && len(ref) <= base64.StdEncoding.EncodedLen(ImageMax)+64
}

func snapshotHash(ref string) (string, bool) {
	prefix := snapshotScheme.FindString(ref)
	return ref[len(prefix):], prefix != ""
}

func inlineImage(ref string) ([]byte, error) {
	header, payload, ok := strings.Cut(ref, ";base64,")
	if ok && len(payload) <= base64.StdEncoding.EncodedLen(ImageMax) && !strings.ContainsAny(payload, "\r\n") {
		data, err := base64.StdEncoding.Strict().DecodeString(payload)
		if err == nil && len(data) <= ImageMax && MIME(data) != "" && header == "data:"+MIME(data) {
			return data, nil
		}
	}
	return nil, errors.New("invalid inline image")
}

func imageHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Use a real image extension so the desktop can open the file directly.
// Keep the same link format and read existing extensionless blobs too.
func imageSuffix(data []byte) string { return "." + strings.TrimPrefix(MIME(data), "image/") }

func snapshotPath(home, hash string) (string, error) {
	dir := filepath.Join(home, "image-blobs")
	if home == "" || !digestName.MatchString(hash) || symlink(dir) {
		return "", errors.New("invalid image snapshot.")
	}
	for _, suffix := range []string{".png", ".jpeg", ".gif", ".webp", ""} {
		path := filepath.Join(dir, hash+suffix)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "", errors.New("invalid image snapshot.")
		}
		return path, nil
	}
	return "", os.ErrNotExist
}

// SnapshotMissing checks availability without reading image data on Enter.
// This does not replace content verification when a snapshot is opened.
func SnapshotMissing(home, ref string) bool {
	hash, ok := snapshotHash(ref)
	if !ok {
		return false
	}
	_, err := snapshotPath(home, hash)
	return err != nil
}

func snapshot(home, hash string) ([]byte, string, error) {
	path, err := snapshotPath(home, hash)
	if err != nil {
		return nil, "", err
	}
	b, err := ReadImage(path, ImageMax)
	if err != nil {
		return nil, "", err
	}
	if suffix := filepath.Ext(path); imageHash(b) != hash || suffix != "" && suffix != imageSuffix(b) {
		return nil, "", errors.New("image snapshot has changed.")
	}
	return b, path, nil
}

// Attachment reads only inline image data or a verified session snapshot.
// The path is empty for inline images such as a draft or an older session.
func Attachment(home, ref string) ([]byte, string, error) {
	if hash, ok := snapshotHash(ref); ok {
		return snapshot(home, hash)
	}
	if !IsAttachment(ref) {
		return nil, "", errors.New("invalid attachment")
	}
	b, err := inlineImage(ref)
	return b, "", err
}

func storeSnapshot(home string, b []byte) (string, error) {
	hash := imageHash(b)
	ref := "gohand-image:" + hash
	dir := filepath.Join(home, "image-blobs")
	if home == "" || symlink(dir) {
		return "", errors.New("invalid image storage directory.")
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if _, _, err := snapshot(home, hash); err == nil {
		return ref, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	target := filepath.Join(dir, hash+imageSuffix(b))
	if err := files.WriteNew(target, b); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		_, _, err = snapshot(home, hash)
		return ref, err
	}
	return ref, nil
}

// Keep the original value if storage fails or a noncanonical data URL
// cannot be reproduced exactly. Never lose a prepared image or alter the wire.
func storeInline(home, ref string) string {
	if !strings.HasPrefix(ref, "data:image/") || !IsAttachment(ref) {
		return ref
	}
	if data, err := inlineImage(ref); err == nil {
		if link, err := storeSnapshot(home, data); err == nil {
			return link
		}
	}
	return ref
}

// Keep every other field intact (including provider-specific cache controls)
// so a trace can reconstruct exactly the message that was on the wire.
func mapImageParts(parts []Item, convert func(string) string) ([]Item, bool) {
	var out []Item
	for i, p := range parts {
		if p["type"] != "input_image" && p["type"] != "image_url" {
			continue
		}
		url := p.String("image_url")
		nested := p.Get("image_url")
		if nested != nil {
			url = nested.String("url")
		}
		if url == "" {
			continue
		}
		changed := convert(url)
		if changed == url {
			continue
		}
		if out == nil {
			out = slices.Clone(parts)
		}
		if nested != nil {
			out[i] = p.With(Item{"image_url": nested.With(Item{"url": changed})})
		} else {
			out[i] = p.With(Item{"image_url": changed})
		}
	}
	if out == nil {
		return parts, false
	}
	return out, true
}

func SnapshotParts(home string, parts []Item) []Item {
	saved, _ := mapImageParts(parts, func(url string) string { return storeInline(home, url) })
	return saved
}

func mapImageItems(items []Item, convert func(string) string) []Item {
	var out []Item
	for i, m := range items {
		if m["role"] != "user" && !isToolResult(m) {
			continue
		}
		key := ImagePartsKey(m)
		if parts, changed := mapImageParts(m.Objects(key), convert); changed {
			if out == nil {
				out = slices.Clone(items)
			}
			out[i] = m.With(Item{key: parts})
		}
	}
	if out == nil {
		return items
	}
	return out
}

// CopySnapshots gives a fork its own verified copy of only the image blobs
// referenced by its input. Content-addressed links need no rewriting.
func CopySnapshots(from, to string, items []Item) error {
	copied := make(map[string]bool)
	var err error
	mapImageItems(items, func(url string) string {
		hash, ok := snapshotHash(url)
		if !ok || copied[hash] || err != nil {
			return url
		}
		var b []byte
		b, _, err = snapshot(from, hash)
		if err == nil {
			_, err = storeSnapshot(to, b)
		}
		copied[hash] = true
		return url
	})
	return err
}

func SnapshotImages(home string, items []Item) []Item {
	return mapImageItems(items, func(url string) string { return storeInline(home, url) })
}

// Keep a missing or damaged link visible so verification reports a mismatch.
func RestoreTraceImages(home string, items []Item) []Item {
	return mapImageItems(items, func(url string) string {
		if hash, ok := snapshotHash(url); ok {
			if b, _, err := snapshot(home, hash); err == nil {
				return DataURL(b)
			}
		}
		return url
	})
}

// ImageFile returns a verified snapshot for the system opener. Unsent drafts,
// old inline images and legacy blobs without an extension use a private copy.
func ImageFile(home, ref, temp string) (string, error) {
	data, path, err := Attachment(home, ref)
	if err != nil {
		return "", err
	}
	if path == "" {
		// The live editor still has the inline data when a turn saves its blob.
		_, path, _ = snapshot(home, imageHash(data))
	}
	if path != "" && filepath.Ext(path) != "" {
		return filepath.Abs(path)
	}
	file, err := os.CreateTemp(temp, "image-*"+imageSuffix(data))
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return filepath.Abs(file.Name())
}
