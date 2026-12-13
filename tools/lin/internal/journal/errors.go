package journal

import "fmt"

// UsageError is an invalid-input / usage condition. The CLI maps it to exit
// code 2, matching the PowerShell archiver's "invalid input" code.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// DataError is a verification or data-integrity condition. The CLI maps it to
// exit code 3, matching the PowerShell archiver's "verification/data failure".
type DataError struct{ msg string }

func (e *DataError) Error() string { return e.msg }

// RefusalError is a safety-rule refusal. The CLI maps it to exit code 4.
type RefusalError struct{ msg string }

func (e *RefusalError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &UsageError{msg: fmt.Sprintf(format, args...)}
}

func dataf(format string, args ...any) error {
	return &DataError{msg: fmt.Sprintf(format, args...)}
}

func refusef(format string, args ...any) error {
	return &RefusalError{msg: fmt.Sprintf(format, args...)}
}

// Refusalf builds a safety refusal error (CLI exit code 4). Callers outside
// this package use it for the same live-home fences the journal tooling applies.
func Refusalf(format string, args ...any) error {
	return refusef(format, args...)
}

// Usagef builds a usage / invalid-input error (CLI exit code 2) for callers
// outside this package, e.g. the local-runtime guards.
func Usagef(format string, args ...any) error {
	return usagef(format, args...)
}

// Dataf builds a verification / data-integrity error (CLI exit code 3) for
// callers outside this package, e.g. artifact digest mismatches.
func Dataf(format string, args ...any) error {
	return dataf(format, args...)
}

// IsUsage reports whether err is a usage / invalid-input error.
func IsUsage(err error) bool {
	_, ok := err.(*UsageError)
	return ok
}

// IsData reports whether err is a verification / data-integrity error.
func IsData(err error) bool {
	_, ok := err.(*DataError)
	return ok
}

// IsRefusal reports whether err is a safety-rule refusal.
func IsRefusal(err error) bool {
	_, ok := err.(*RefusalError)
	return ok
}
