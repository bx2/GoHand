package cli

import (
	"os"
	"os/exec"
	"runtime"

	"gohand/internal/model"
)

// Test only painted cells, including the cropped portion of a scrolled image.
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
	if overSSH() {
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
	home, temp := u.s.Path, u.imageTemp
	u.openExternal("image", func() (string, error) { return model.ImageFile(home, ref, temp) })
}

func (u *app) openLink(raw string) {
	if overSSH() {
		u.show("Can't open links on your desktop over SSH")
		return
	}
	dir := u.c.Dir
	u.openExternal("link", func() (string, error) { return linkDestination(dir, raw) })
}

func overSSH() bool { return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" }

func desktopOpener() string {
	if runtime.GOOS == "darwin" {
		return "open"
	}
	return "xdg-open"
}

func (u *app) openExternal(kind string, resolve func() (string, error)) {
	home, ctx, events := u.s.Path, u.ctx, u.events
	go func() {
		path, err := resolve()
		if err == nil {
			err = exec.CommandContext(ctx, desktopOpener(), path).Run()
		}
		select {
		case events <- event{done: func() {
			if err != nil && u.s.Path == home {
				u.show("Couldn't open the " + kind + " in the default app")
			}
		}}:
		case <-ctx.Done():
		}
	}()
}
