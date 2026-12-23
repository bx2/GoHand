package cli

import (
	"strings"
	"testing"
)

func TestParseRetiredAuthCommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"login"}, "gohand auth chatgpt"},
		{[]string{"logout"}, "gohand auth forget"},
		{[]string{"login", "private-value"}, "gohand auth"},
		{[]string{"--model", "test", "login", "openai", "private-value"}, "gohand auth openai"},
		{[]string{"logout", "--key-env", "private-value"}, "gohand auth forget"},
	} {
		_, err := parse(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), "private-value") {
			t.Errorf("parse(%q): want migration hint without argument values, got %v", tc.args, err)
		}
	}
}

func TestParseAuthWordsAsPrompts(t *testing.T) {
	for _, word := range []string{"login", "logout"} {
		for _, flag := range []string{"-p", "--print"} {
			o, err := parse([]string{flag, word})
			if err != nil || !o.print || o.task != word || o.command != "" {
				t.Errorf("%s %s: got %+v, %v", flag, word, o, err)
			}
		}
		for _, args := range [][]string{{"--", word}, {word + " is broken"}} {
			o, err := parse(args)
			if err != nil || o.first != args[len(args)-1] || o.command != "" {
				t.Errorf("parse(%q): got %+v, %v", args, o, err)
			}
		}
	}
}
