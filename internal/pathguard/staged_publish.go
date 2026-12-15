package pathguard

import "fmt"

// FilePublication identifies an exclusively published, confirmed file. The
// source bytes remain owned by the caller and are never removed or modified.
type FilePublication struct {
	Output string
	Digest string
	Bytes  int64
}

// FilePublicationCommittedError means the exclusive destination link was
// created, but its identity, bytes, location or durability was not confirmed.
// Output is the requested canonical path, not a confirmed current location.
// Callers must retain this identity and must not blindly retry or remove it.
type FilePublicationCommittedError struct {
	Output string
	Digest string
	Err    error
}

func (e *FilePublicationCommittedError) Error() string {
	return fmt.Sprintf("file publication committed but unconfirmed: requested output %s expected digest %s: %v", e.Output, e.Digest, e.Err)
}

func (e *FilePublicationCommittedError) Unwrap() error { return e.Err }

// PublishStagedFileOutside copies an expected byte identity to a new file
// outside sourceRoot. Streaming, publication, confirmation and cleanup use a
// pinned destination directory. No existing destination is ever overwritten.
// It is supported on Darwin and Linux; other platforms fail closed.
func PublishStagedFileOutside(sourceRoot, stagedPath, destination, expectedDigest string, expectedSize int64) (FilePublication, error) {
	return publishStagedFileOutside(sourceRoot, stagedPath, destination, expectedDigest, expectedSize)
}
