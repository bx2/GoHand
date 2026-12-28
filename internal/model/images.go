package model

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gohand/internal/config"
	"gohand/internal/files"
)

const ImageMax = 20000000

var urlScheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
var digestName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Read both generations of snapshot URLs so old transcripts and trace entries
// still resolve against their original blobs. Only write the current scheme.
var snapshotScheme = regexp.MustCompile(`^(?:go|free)hand-image:`)

func MIME(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func ReadImage(path string, limit int) ([]byte, error) {
	if !files.Exists(path) {
		return nil, errors.New("image does not exist or is not a regular file.")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errors.New("image is too large.")
	}
	if MIME(b) == "" {
		return nil, errors.New("not a supported PNG, JPEG, GIF or WEBP image.")
	}
	return b, nil
}

func DataURL(b []byte) string {
	return "data:" + MIME(b) + ";base64," + base64.StdEncoding.EncodeToString(b)
}

func imageURL(p Item) string {
	switch p.String("type") {
	case "image":
		s := p.Get("source")
		if s.String("type") == "base64" && s.String("data") != "" {
			return "data:" + s.String("media_type") + ";base64," + s.String("data")
		}
		if u := s.String("url"); u != "" {
			return u
		}
	case "input_image", "image_url":
		for x := p; x != nil; x = x.Get("image_url") {
			if u := x.String("url"); u != "" {
				return u
			}
			if u := x.String("image_url"); u != "" {
				return u
			}
		}
	default:
		return ""
	}
	return p.String("path")
}

func imageDetail(p Item) string {
	detail := p.String("detail")
	if d := p.Get("image_url").String("detail"); d != "" {
		detail = d
	}
	return detail
}

func imagePart(provider string, p Item, link string) Item {
	detail := imageDetail(p)
	opts := Item{}
	if slices.Contains([]string{"high", "low", "auto"}, detail) || provider == config.Responses && detail == "original" {
		opts["detail"] = detail
	}
	if provider == config.Responses {
		return opts.With(Item{"type": "input_image", "image_url": link})
	}
	return p.Pick("cache_control").With(Item{"type": "image_url", "image_url": opts.With(Item{"url": link})})
}

func imageText(provider string, p Item, text string) Item {
	if provider == config.Responses {
		return Input(text)
	}
	return p.Pick("cache_control").With(Item{"type": "text", "text": text})
}

func replaceImages(provider string, items []Item, includeTools bool, convert func(Item, string) (string, error)) []Item {
	out := slices.Clone(items)
	for i, it := range items {
		if it.String("role") != "user" && !(includeTools && isToolResult(it)) {
			continue
		}
		key := ImagePartsKey(it)
		parts := slices.Clone(it.Objects(key))
		changed := false
		for j, p := range parts {
			u := imageURL(p)
			if u == "" {
				continue
			}
			link, err := convert(p, u)
			if err != nil {
				parts[j] = imageText(provider, p, "[harness] image not sent: "+err.Error())
			} else if link != "" {
				// Native inline parts may carry provider options outside our schema.
				if strings.HasPrefix(u, "data:image/") && p.String("image_url") == u {
					parts[j] = p.With(Item{"image_url": link})
				} else if nested := p.Get("image_url"); strings.HasPrefix(u, "data:image/") && nested.String("url") == u {
					parts[j] = p.With(Item{"image_url": nested.With(Item{"url": link})})
				} else {
					parts[j] = imagePart(provider, p, link)
				}
			} else {
				continue
			}
			changed = true
		}
		if changed {
			out[i] = it.With(Item{key: parts})
		}
	}
	return out
}

func symlink(path string) bool {
	f, err := os.Lstat(path)
	return err == nil && f.Mode()&os.ModeSymlink != 0
}

func local(c config.Config, home, raw string) ([]byte, error) {
	if strings.HasPrefix(strings.ToLower(raw), "file:") {
		u, err := url.Parse(raw)
		if err != nil || u.Host != "" && strings.ToLower(u.Host) != "localhost" || !filepath.IsAbs(u.Path) {
			return nil, errors.New("not a local file URL.")
		}
		raw = u.Path
	}
	if strings.ContainsRune(raw, 0) {
		return nil, errors.New("local image path contains a NUL byte.")
	}
	if strings.HasPrefix(raw, "~/") {
		raw = filepath.Join(os.Getenv("HOME"), raw[2:])
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(c.Dir, raw)
	}
	target, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return nil, errors.New("image does not exist or is not a regular file.")
	}
	roots := []string{c.Dir, os.TempDir(), "/tmp"}
	if images := filepath.Join(home, "images"); !symlink(images) {
		roots = append(roots, images)
	}
	for _, dir := range roots {
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(root, target)
		if err == nil && filepath.IsLocal(rel) && rel != "." {
			return ReadImage(target, ImageMax)
		}
	}
	return nil, errors.New("image is outside the working, attachment and temporary directories.")
}

// ViewImage freezes the prepared local image, not its path or original bytes.
func ViewImage(c config.Config, home, path, detail string) (Item, error) {
	switch detail {
	case "", "high":
		detail = "high"
	case "original":
		if c.Provider != config.Responses {
			return nil, errors.New("original detail requires Responses")
		}
	default:
		return nil, errors.New("invalid image detail")
	}
	b, err := local(c, home, path)
	if err != nil {
		return nil, err
	}
	// prepareImage tolerates malformed PNG headers for legacy transcripts.
	if _, _, err := image.DecodeConfig(bytes.NewReader(b)); err != nil {
		return nil, err
	}
	b, err = prepareImage(b, c.ImageLimit, detail == "original")
	if err != nil {
		return nil, err
	}
	// The budget fast path checks dimensions, not pixel data. Reject
	// truncated files here rather than invalidating other images on retry.
	if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
		return nil, err
	}
	link, err := storeSnapshot(home, b)
	if err != nil {
		return nil, err
	}
	return Item{"type": "input_image", "image_url": link, "detail": detail}, nil
}

func Capture(c config.Config, home string, items []Item) []Item {
	return replaceImages(c.Provider, items, false, func(part Item, raw string) (string, error) {
		if strings.HasPrefix(raw, "data:image/") {
			// Outgoing rebuilds the native part. Only freeze a transcript edit if
			// the whole part (including detail and provider options) round-trips.
			if nested := part.Get("image_url"); nested != nil {
				part = part.With(Item{"image_url": nested})
			}
			if reflect.DeepEqual(part, imagePart(c.Provider, part, raw)) {
				if ref := storeInline(home, raw); ref != raw {
					return ref, nil
				}
			}
			return "", nil
		}
		if urlScheme.MatchString(raw) && !strings.HasPrefix(strings.ToLower(raw), "file:") {
			return "", nil
		}
		b, err := local(c, home, raw)
		if err != nil {
			return "", err
		}
		return storeSnapshot(home, b)
	})
}

func Outgoing(provider, home string, items []Item) []Item {
	return outgoing(config.Config{Provider: provider}, home, items, nil)
}

type wireImageKey struct {
	hash     string
	limit    int
	original bool
}

// Keep only resized data URLs across requests, not source images or transcripts.
const (
	maxWireImages = 64
	maxWireBytes  = 16 << 20
)

type wireImageCache struct {
	mu   sync.Mutex
	urls map[wireImageKey]string
	size int
}

var wireImages = wireImageCache{urls: make(map[wireImageKey]string)}

func (c *wireImageCache) get(key wireImageKey) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.urls[key]
}

func (c *wireImageCache) put(key wireImageKey, url string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(url) > maxWireBytes || c.urls[key] != "" {
		return
	}
	// Evict in arbitrary order: dropping the oldest would miss every image
	// on repeated sequential replays just over capacity.
	for k, v := range c.urls {
		if len(c.urls) < maxWireImages && c.size+len(url) <= maxWireBytes {
			break
		}
		delete(c.urls, k)
		c.size -= len(v)
	}
	key.hash = strings.Clone(key.hash)
	c.urls[key] = url
	c.size += len(url)
}

func outgoing(c config.Config, home string, items []Item, refs map[string]files.Version) []Item {
	cache := map[wireImageKey]string{}
	return replaceImages(c.Provider, items, true, func(part Item, raw string) (string, error) {
		original := c.Provider == config.Responses && imageDetail(part) == "original"
		hash, ok := snapshotHash(raw)
		if !ok {
			if !strings.HasPrefix(raw, "data:image/") {
				return "", nil
			}
			data, err := inlineImage(raw)
			if err != nil {
				// Keep legacy malformed parts untouched, but never forward
				// a payload that could exceed the input byte cap.
				if len(raw) >= base64.StdEncoding.EncodedLen(ImageMax) {
					return "", err
				}
				return "", nil
			}
			prepared, err := prepareImage(data, c.ImageLimit, original)
			if err != nil || bytes.Equal(data, prepared) {
				return "", err
			}
			return DataURL(prepared), nil
		}
		key := wireImageKey{hash, c.ImageLimit, original}
		if link := cache[key]; link != "" {
			return link, nil
		}
		// Record the version *before* validation. A failed read or concurrent
		// change must not let an omitted image masquerade as an accepted one.
		if refs != nil {
			path, _ := snapshotPath(home, hash)
			refs[hash] = files.FileVersion(path)
		}
		b, _, err := snapshot(home, hash)
		if err != nil {
			if refs != nil {
				refs[hash] = files.Version{}
			}
			return "", err
		}
		// Only a freshly verified snapshot can authorize reuse of a derivative.
		link := wireImages.get(key)
		if link == "" {
			prepared, err := prepareImage(b, c.ImageLimit, original)
			if err != nil {
				return "", err
			}
			link = DataURL(prepared)
			if !bytes.Equal(b, prepared) {
				wireImages.put(key, link)
			}
		}
		cache[key] = link
		return link, nil
	})
}

func StripImages(provider string, items []Item) ([]Item, int) {
	n := 0
	for i, it := range items {
		key := ImagePartsKey(it)
		parts := slices.Clone(it.Objects(key))
		changed := false
		for j, p := range parts {
			if slices.Contains([]string{"image_url", "input_image", "image"}, p.String("type")) {
				n++
				changed = true
				parts[j] = imageText(provider, p, "[harness] an attached image was removed because the API rejected it as invalid image data]")
			}
		}
		if changed {
			items[i] = it.With(Item{key: parts})
		}
	}
	return items, n
}

func Viewed(items []Item) []Item {
	var sizes []Item
	for _, it := range items {
		if it.String("role") != "user" || len(Text(it["content"])) > 400 {
			return nil
		}
		for _, p := range it.Objects("content") {
			payload := imageURL(p)
			if payload == "" {
				continue
			}
			if _, data, ok := strings.Cut(payload, "base64,"); ok {
				payload = data
			}
			size := Item{"kb": len(payload) * 3 / 4 / 1024}
			raw, _ := base64.StdEncoding.DecodeString(payload[:min(len(payload), 87384)])
			if len(raw) >= 24 && MIME(raw) == "image/png" {
				size["w"] = binary.BigEndian.Uint32(raw[16:])
				size["h"] = binary.BigEndian.Uint32(raw[20:])
			} else if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil {
				size["w"] = cfg.Width
				size["h"] = cfg.Height
			}
			sizes = append(sizes, size)
		}
	}
	return sizes
}
