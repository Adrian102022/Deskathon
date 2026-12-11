package storage

import "context"

// BucketName is the single private Supabase Storage bucket shared with Next.js.
const BucketName = "expedia-files"

// ObjectStore defines the contract for reading ready case documents and storing verified artifacts
// using the same reserve -> upload -> ready protocol implemented in Next.js.
type ObjectStore interface {
	Download(ctx context.Context, objectKey string) ([]byte, error)
	Upload(ctx context.Context, objectKey, mediaType string, data []byte) error
	Remove(ctx context.Context, objectKey string) error
}
