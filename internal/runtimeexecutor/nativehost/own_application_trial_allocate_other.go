//go:build !linux

package nativehost

import "errors"

// A trial runs on Linux only (Trial refuses before it needs these).

type trialAllocations struct{}

func (*trialAllocations) Close() {}
func (*trialAllocations) Kill()  {}

func trialSeccompProfile(string) ([]byte, error) {
	return nil, errors.New("a trial needs Linux")
}

func answerTrialAllocations(string, func(error)) (*trialAllocations, error) {
	return nil, errors.New("a trial needs Linux")
}
