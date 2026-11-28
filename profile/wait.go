package profile

import (
	"fmt"
	"github.com/zclconf/go-cty/cty"
	"regexp"
	"time"
)

var waitDurationPattern = regexp.MustCompile(`^[+0-9.smh]+$`)

func waitAction(op Op, args []cty.Value) (action, error) {
	if len(args) != 1 || !isType(args[0], cty.String) {
		return action{}, fmt.Errorf("wait() requires one string duration")
	}
	duration, err := waitDuration(args[0].AsString())
	if err != nil {
		return action{}, err
	}
	return action{step: Step{Op: OpWait, Duration: duration, Text: "wait " + duration.String()}}, nil
}

func waitDuration(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	validRange := d >= time.Second && d <= time.Hour
	validSyntax := waitDurationPattern.MatchString(value) && d%time.Second == 0
	if err != nil || !validRange || !validSyntax {
		return 0, fmt.Errorf("invalid wait duration %q: use s, m or h, whole seconds from 1s to 1h", value)
	}
	return d, nil
}
