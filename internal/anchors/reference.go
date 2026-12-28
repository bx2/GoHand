package anchors

import (
	"regexp"
	"strconv"
	"strings"
)

// Reference addresses a topic in the current conversation. Zero revision
// means the topic itself. Keep numeric identity independent of presentation.
type Reference struct {
	ID       int
	Revision int
}

const topicPrefix = "gohand://topic/"
const aliasPattern = `[A-Za-z][A-Za-z0-9]{2}`
const positive = `[1-9][0-9]*`

var shorthand = regexp.MustCompile(`^(#?` + aliasPattern + `|#` + positive + `)(?:/?v(` + positive + `))?$`)
var topicPath = regexp.MustCompile(`^(` + aliasPattern + `)(?:/v(` + positive + `))?$`)

// ParseReference accepts a single address, not arbitrary Markdown. The
// unseparated v suffix and numeric forms remain valid in old conversations.
func ParseReference(s string) (Reference, bool) {
	var match []string
	if path, ok := strings.CutPrefix(s, topicPrefix); ok {
		match = topicPath.FindStringSubmatch(path)
	} else {
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			s = s[1 : len(s)-1]
		}
		match = shorthand.FindStringSubmatch(s)
	}
	if match == nil {
		return Reference{}, false
	}
	id := markerID(strings.TrimPrefix(match[1], "#"))
	if id < 1 || id > capacity {
		return Reference{}, false
	}
	ref := Reference{ID: id}
	if match[2] != "" {
		n, err := strconv.Atoi(match[2])
		if err != nil {
			return Reference{}, false
		}
		ref.Revision = n
	}
	return ref, true
}

func (r Reference) String() string {
	s := label(r.ID)
	if s == "" || r.Revision < 0 {
		return ""
	}
	if r.Revision != 0 {
		s += "/v" + strconv.Itoa(r.Revision)
	}
	return s
}

func (r Reference) URI() string {
	if s := r.String(); s != "" {
		return topicPrefix + s
	}
	return ""
}

func Display(ref string) string {
	r, _ := ParseReference(ref)
	return r.String()
}
