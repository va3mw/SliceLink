package netcheck

import (
	"context"
	"errors"
	"testing"
)

func TestOneSiteIsEnough(t *testing.T) {
	for _, c := range []struct {
		up   string
		want bool
	}{{"a", true}, {"b", true}, {"c", true}, {"none", false}} {
		m := &Monitor{sites: []string{"a", "b", "c"}, dial: func(_ context.Context, s string) error {
			if s == c.up {
				return nil
			}
			return errors.New("unreachable")
		}}
		for range 3 { // whichever site is asked first
			if got := m.online(context.Background()); got != c.want {
				t.Errorf("only %s up: online = %v", c.up, got)
			}
		}
	}
}
