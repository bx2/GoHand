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

var topicPath = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{2})(?:/v([1-9][0-9]*))?$`)

// ParseReference accepts an @mention, topic path, bracketed shorthand or a GoHand URI.
func ParseReference(s string) (Reference, bool) {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	} else if strings.HasPrefix(s, "@") {
		s = s[1:]
	} else {
		s = strings.TrimPrefix(s, topicPrefix)
	}
	return parsePath(s)
}

func parsePath(s string) (Reference, bool) {
	match := topicPath.FindStringSubmatch(s)
	if match == nil {
		return Reference{}, false
	}
	r := Reference{ID: markerID(match[1])}
	if match[2] != "" {
		n, err := strconv.Atoi(match[2])
		if err != nil {
			return Reference{}, false
		}
		r.Revision = n
	}
	return r, true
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
