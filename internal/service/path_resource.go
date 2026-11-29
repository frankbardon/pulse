package service

import "github.com/frankbardon/pulse/errors"

// pathResourceError is the SERVICE_RESOURCE error for a cohort, shard
// archive or shard source file that could not be opened, sized or
// read. details.path is the path exactly as the message names it (the
// caller's path, relative to the instance Fs), so a client can tell
// which file failed without parsing the message — the same key the
// no-execute surfaces (predict, inspect) set on an unopenable cohort.
// The filesystem error stays the Cause.
func pathResourceError(err error, message, path string) *errors.CodedError {
	ce := errors.WrapCodedError(err, errors.SERVICE_RESOURCE, message)
	ce.Details = map[string]any{"path": path}
	return ce
}
