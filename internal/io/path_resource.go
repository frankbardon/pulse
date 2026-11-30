package io

import "github.com/frankbardon/pulse/errors"

// pathResourceError is the SERVICE_RESOURCE error for a cohort or
// archive file that could not be opened: details.path is the path as
// the message names it (the same key readingPulseFileError and the
// service's opens set), the filesystem error the Cause.
func pathResourceError(err error, message, path string) *errors.CodedError {
	ce := errors.WrapCodedError(err, errors.SERVICE_RESOURCE, message)
	ce.Details = map[string]any{"path": path}
	return ce
}
