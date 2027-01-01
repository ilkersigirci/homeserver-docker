package common

import "os"

// The gallery and the admin console must agree on which link serves private sites.
func IsGalleryShare(id string) bool {
	return id != "" && id == os.Getenv("FILESTASH_ARTIFACTS_SHARE_ID")
}
