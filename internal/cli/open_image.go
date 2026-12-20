package cli

import (
	"os"
	"os/exec"
	"runtime"

	"gohand/internal/model"
)

// Test only painted cells, including the cropped portion of a scrolled image.
// A marker in the chat, a file name or a URL is never itself a click target.
func (u *app) imageAt(x, y int) *previewImage {
	if !u.previewsEnabled() {
		return nil
	}
	for _, p := range u.placements {
		if x < p.X || y < p.Y || x >= p.X+p.Columns || y >= p.Y+p.Rows {
			continue
		}
		for _, image := range u.thumbnails {
			if image.thumb == p.Image {
				return image
			}
		}
		for _, images := range u.sentImages {
			for _, image := range images {
				if image.thumb == p.Image {
					return image
				}
			}
		}
	}
	return nil
}

func (u *app) openImage(ref string) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		u.show("Can't open a local image viewer over SSH")
		return
	}
	if u.imageTemp == "" {
		dir, err := os.MkdirTemp("", "gohand-images-*")
		if err != nil {
			u.show("Couldn't prepare a private image folder")
			return
		}
		u.imageTemp = dir
	}
	home, temp, ctx, events := u.s.Path, u.imageTemp, u.ctx, u.events
	go func() {
		path, err := model.ImageFile(home, ref, temp)
		if err == nil {
			name := "xdg-open"
			if runtime.GOOS == "darwin" {
				name = "open"
			}
			err = exec.CommandContext(ctx, name, path).Run()
		}
		select {
		case events <- event{done: func() {
			if err != nil && u.s.Path == home {
				u.show("Couldn't open the image in the default app")
			}
		}}:
		case <-ctx.Done():
		}
	}()
}
