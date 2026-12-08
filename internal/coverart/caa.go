package coverart

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Archive is the Cover Art Archive client. The service is a mirror of uploads to
// Internet Archive, so its image endpoints answer with a 307 to a CDN and the payloads
// are real scans: the body limit is a cover's, not a JSON document's.
type Archive struct {
	*client
}

// NewArchive builds a client paced at ArchiveMinGap. CAA documents no rate limit, which
// is a licence to be fast and not to be careless: the gap stays, and a 503 is still
// honoured as a rate limit.
func NewArchive(o Options) *Archive {
	return &Archive{client: newClient(o, ArchiveBase, ArchiveMinGap, DefaultCAATimeout, CAABodyLimit)}
}

// Art is one cover image as the archive served it.
type Art struct {
	Data []byte
	MIME string
	// URL is the canonical archive address for the album, not the CDN the bytes
	// actually came from, so provenance stays readable years later.
	URL string
	// ImageID is the archive's own number for this picture, 0 when the listing was
	// unavailable.
	ImageID int64
	// Approved marks a picture the community has checked against the release.
	Approved bool
}

// listing is the archive's JSON for one release: which images exist, which is the front,
// and whether it has been approved. The listing is also the cheapest way to learn that a
// release has no art at all — one 404 here replaces three image requests that would each
// be a 404.
type listing struct {
	Images []struct {
		ID       int64    `json:"id"`
		Types    []string `json:"types"`
		Front    bool     `json:"front"`
		Approved bool     `json:"approved"`
	} `json:"images"`
}

// front picks the cover image: the frame says "Front" when the upload was labelled, and
// the first image is what a listener sees when it was not.
func (l listing) front() (id int64, approved bool, ok bool) {
	for _, img := range l.Images {
		if img.Front || hasType(img.Types, "Front") {
			return img.ID, img.Approved, true
		}
	}
	if len(l.Images) > 0 {
		return l.Images[0].ID, l.Images[0].Approved, true
	}
	return 0, false, false
}

func hasType(types []string, want string) bool {
	for _, t := range types {
		if strings.EqualFold(strings.TrimSpace(t), want) {
			return true
		}
	}
	return false
}

// artSizes are the thumbnails the archive renders, tried in order. It produces 250, 500
// and 1200 only (the "small"/"large" names are deprecated aliases), so a 1000px library
// specification is met by downscaling the 1200 locally rather than by asking for a size
// that does not exist. "" is the un-scaled original, the last resort.
var artSizes = []string{"500", "1200", ""}

// ReleaseArt fetches the front cover of one release. The listing is read first, so a
// release without art costs one request; the image then comes from the smallest size that
// exists and a 404 on one size falls through to the next.
func (c *Archive) ReleaseArt(ctx context.Context, mbid string) (Art, error) {
	if !ValidMBID(mbid) {
		return Art{}, ErrNotFound
	}
	base := "/release/" + mbid
	art := Art{URL: c.base + base + "/front"}
	var l listing
	err := c.getJSON(ctx, base, url.Values{}, &l)
	switch {
	case err == nil:
		if id, approved, ok := l.front(); ok {
			art.ImageID, art.Approved = id, approved
		}
	case errors.Is(err, ErrRateLimited):
		return Art{}, err
	case errors.Is(err, ErrNotFound):
		// The listing answers 404 for a release with no submitted art, which is a
		// definitive answer about this album: the image endpoints would each 404 too.
		return Art{}, ErrNotFound
	default:
		// A mirror that cannot answer the listing still serves the images, so the
		// cascade continues without the approval mark.
	}
	data, mime, err := c.cascade(ctx, base)
	if err != nil {
		return Art{}, err
	}
	art.Data, art.MIME = data, mime
	return art, nil
}

// ReleaseGroupArt fetches the cover shared by every pressing of an album. The archive
// publishes no JSON listing for a release group, so the size cascade is the whole
// request here, and the result carries no approval mark.
func (c *Archive) ReleaseGroupArt(ctx context.Context, rgmbid string) (Art, error) {
	if !ValidMBID(rgmbid) {
		return Art{}, ErrNotFound
	}
	base := "/release-group/" + rgmbid
	data, mime, err := c.cascade(ctx, base)
	if err != nil {
		return Art{}, err
	}
	return Art{Data: data, MIME: mime, URL: c.base + base + "/front"}, nil
}

// cascade walks front-500 → front-1200 → front. Each 404 tries the next size; a rate
// limit ends the attempt because it says nothing about whether the album has a cover.
func (c *Archive) cascade(ctx context.Context, base string) (data []byte, mime string, err error) {
	for _, size := range artSizes {
		path := base + "/front"
		if size != "" {
			path += "-" + size
		}
		body, contentType, reqErr := c.get(ctx, path, url.Values{}, "")
		if reqErr != nil {
			if errors.Is(reqErr, ErrRateLimited) {
				return nil, "", reqErr
			}
			if !errors.Is(reqErr, ErrNotFound) {
				return nil, "", reqErr
			}
			continue
		}
		if m := imageMIME(contentType, body); m != "" {
			return body, m, nil
		}
	}
	return nil, "", ErrNotFound
}

// imageMIME accepts a picture and rejects everything else. An error page served with 200
// must not be stored as album art, so the sniffed type decides and the declared one only
// refines it.
func imageMIME(contentType string, body []byte) string {
	sniffed := http.DetectContentType(body)
	if !strings.HasPrefix(sniffed, "image/") {
		return ""
	}
	declared := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if strings.HasPrefix(declared, "image/") {
		return declared
	}
	return sniffed
}
