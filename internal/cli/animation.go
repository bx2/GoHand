package cli

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/rivo/uniseg"
)

// Precompute the two color ramps when the theme changes, not for each letter.
var activityDot, activityLight [101]string

func activityPalette(light bool, colors paletteColors) {
	depth := os.Getenv("COLORTERM")
	type rgb [3]int
	ramp := func(dst *[101]string, from, to rgb, first, last int) {
		for i := range dst {
			mix := func(a, b int) int { return (a*(100-i) + b*i + 50) / 100 }
			if depth == "truecolor" || depth == "24bit" {
				dst[i] = fmt.Sprintf("\x1b[38;2;%d;%d;%dm", mix(from[0], to[0]), mix(from[1], to[1]), mix(from[2], to[2]))
			} else {
				dst[i] = fmt.Sprintf("\x1b[38;5;%dm", mix(first, last))
			}
		}
	}
	// The activity dot ranges from a muted tint to the accent. The moving
	// highlight goes toward white on dark backgrounds and ink on light ones.
	if light {
		ramp(&activityDot, rgb{101, 97, 153}, rgb{107, 63, 242}, 60, colors.accent)
		ramp(&activityLight, rgb{102, 102, 107}, rgb{20, 20, 22}, colors.dim, 233)
	} else {
		ramp(&activityDot, rgb{158, 152, 192}, rgb{164, 139, 255}, 139, colors.accent)
		ramp(&activityLight, rgb{156, 156, 161}, rgb{245, 245, 246}, colors.dim, 255)
	}
}

func animatedActivity(label string, age time.Duration) string {
	if accent == "" {
		return " ● " + label
	}
	seconds := age.Seconds()
	pulse := .5 + .5*math.Sin(seconds*2*math.Pi/2.6)
	var line strings.Builder
	line.WriteString(activityDot[int(math.Round(100*pulse))])
	line.WriteString(" ● ")
	line.WriteString(activitySweep(label, age))
	return line.String()
}

func activitySweep(label string, age time.Duration) string {
	if accent == "" {
		return label
	}
	var line strings.Builder
	seconds := age.Seconds()

	// Sweep about nine letters a second, taking at least three seconds per pass.
	span := float64(uniseg.GraphemeClusterCount(label) + 8)
	period := max(3, span/9)
	center := math.Mod(seconds, period)/period*span - 4
	g := uniseg.NewGraphemes(label)
	last := ""
	for i := 0; g.Next(); i++ {
		lit := math.Pow(max(0, 1-math.Abs(float64(i)-center)/5), 1.2)
		color := activityLight[int(math.Round(100*lit))]
		if color != last {
			line.WriteString(color)
			last = color
		}
		line.WriteString(g.Str())
	}
	return line.String()
}
