package server

// Asset authority for portable services and their retained versions
//. The Planner-only parts (pruning a Planner save's files,
// moving a personal service, library-wide presentation edits) aren't part of this server.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
)

// hashSet is a sorted set of hashes (Rust's BTreeSet<BlobHash>).
type hashSet map[BlobHash]bool

func newHashSet(hashes ...BlobHash) hashSet {
	s := hashSet{}
	for _, h := range hashes {
		s[h] = true
	}
	return s
}

func (s hashSet) sorted() []BlobHash {
	out := make([]BlobHash, 0, len(s))
	for h := range s {
		out = append(out, h)
	}
	slices.Sort(out)
	return out
}

func (s hashSet) subsetOf(o hashSet) bool {
	for h := range s {
		if !o[h] {
			return false
		}
	}
	return true
}

func (s hashSet) union(o hashSet) hashSet {
	out := hashSet{}
	for h := range s {
		out[h] = true
	}
	for h := range o {
		out[h] = true
	}
	return out
}

func teamServicesCanAttach(c *Conn, user ID, app Name, hash BlobHash) (bool, error) {
	ok, err := blobsHasGrant(c, user, app, hash)
	if err != nil || ok {
		return ok, err
	}
	return teamServicesAssetReadable(c, user, hash)
}

func assetsAuthorize(c *Conn, user ID, app Name, hashes hashSet) error {
	if len(hashes) > Refs {
		return invalid("A service uses too many files.")
	}
	// Legacy personal/shared record visibility does not confer authority to attach an asset
	// to a team service. The caller needs an upload grant or active team visibility.
	for _, h := range hashes.sorted() {
		ok, err := teamServicesCanAttach(c, user, app, h)
		if err != nil {
			return err
		}
		if !ok {
			return invalid("You don't have access to a file used by this service.")
		}
	}
	return nil
}

func assetsValidate(store *Blobs, body Portable, refs hashSet) error {
	if err := assetsValidateBody(body); err != nil {
		return err
	}
	required, err := assetsRequired(store, body, refs)
	if err != nil {
		return err
	}
	return assetsValidateRefs(body, refs, required)
}

func assetsValidateBody(body Portable) error {
	if len(body.JSON()) > BodyBytes {
		return invalid("That service is too large.")
	}
	return body.validate()
}

func assetsValidateRefs(body Portable, refs, required hashSet) error {
	if !required.subsetOf(refs) {
		return invalid("A file used by this service is missing from its refs.")
	}
	for h := range required {
		if _, ok := body.Files[h]; !ok {
			return invalid("A file used by this service is missing its file information.")
		}
	}
	return nil
}

// assetsRequired only opens a presentation after its hash has been checked against
// authorized refs.
func assetsRequired(store *Blobs, body Portable, available hashSet) (hashSet, error) {
	direct, presentations, err := assetsReferenced(body)
	if err != nil {
		return nil, err
	}
	required, err := withPresentationRefs(store, direct, presentations, available)
	if err != nil {
		return nil, err
	}
	// Published desktop saves can intentionally carry file information beyond the outline.
	for h := range body.Files {
		required[h] = true
	}
	return required, nil
}

func assetsReferenced(body Portable) (hashSet, hashSet, error) {
	direct, presentations := hashSet{}, hashSet{}
	err := collectAssets(body.List, body, direct, presentations)
	return direct, presentations, err
}

func withPresentationRefs(store *Blobs, direct, presentations, available hashSet) (hashSet, error) {
	if !presentations.subsetOf(available) {
		return nil, invalid("A presentation used by this service is missing from its refs.")
	}
	budget := uint64(64 * 1024 * 1024)
	for _, h := range presentations.sorted() {
		if err := readPresentation(store, h, direct, &budget); err != nil {
			return nil, err
		}
	}
	for h := range presentations {
		direct[h] = true
	}
	return direct, nil
}

func blobRef(value string) (BlobHash, error) {
	raw, ok := strings.CutPrefix(value, "blob:")
	if ok {
		if h, err := ParseBlobHash(raw); err == nil {
			return h, nil
		}
	}
	return "", invalid("Service asset paths must be blob references.")
}

func collectAssets(value any, body Portable, direct, presentations hashSet) error {
	switch v := value.(type) {
	case object:
		for _, key := range sortedKeys(v) {
			child := v[key]
			if key == "laneSyncLocal" || key == "laneSyncSource" {
				return invalid("Personal sync fields cannot be saved to a team service.")
			}
			s, isString := child.(string)
			if key == "src" && isString {
				if err := assetSource(s, body, direct, presentations); err != nil {
					return err
				}
				continue
			}
			if (key == "path" || key == "template" || key == "background") && isString && s != "" && !(key == "background" && isColor(s)) {
				h, err := blobRef(s)
				if err != nil {
					return err
				}
				presentation := false
				if key == "path" {
					if name, ok := body.Files[h]["name"].(string); ok {
						if dot := strings.LastIndexByte(name, '.'); dot >= 0 && strings.EqualFold(name[dot+1:], "bcog") {
							presentation = true
						}
					}
				}
				if key == "template" || presentation {
					presentations[h] = true
				} else {
					direct[h] = true
				}
				continue
			}
			if err := collectAssets(child, body, direct, presentations); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range v {
			if err := collectAssets(e, body, direct, presentations); err != nil {
				return err
			}
		}
	}
	return nil
}

func isColor(value string) bool {
	hex, ok := strings.CutPrefix(value, "#")
	if !ok {
		return false
	}
	switch len(hex) {
	case 3, 4, 6, 8:
	default:
		return false
	}
	for i := 0; i < len(hex); i++ {
		if !isHex(hex[i]) {
			return false
		}
	}
	return true
}

// strictJSON is serde_json::from_str / from_reader: one value, then only whitespace.
func strictJSON(data []byte) (any, error) {
	raw, end, err := parseRaw(data)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimLeft(data[end:], " \t\r\n")) > 0 {
		return nil, errors.New("trailing characters")
	}
	return materialize(raw)
}

func assetSource(src string, body Portable, direct, presentations hashSet) error {
	scheme, rest, found := strings.Cut(src, ":")
	if !found {
		return invalid("That service item has an unsupported source.")
	}
	switch {
	case scheme == "file":
		h, err := blobRef(rest)
		if err != nil {
			return err
		}
		presentations[h] = true
	case scheme == "media":
		h, err := blobRef(rest)
		if err != nil {
			return err
		}
		direct[h] = true
	case scheme == "countdown" && rest == "", scheme == "section":
	case scheme == "song", scheme == "scripture", scheme == "trivia", scheme == "qr", scheme == "countdown":
		value, err := strictJSON([]byte(rest))
		if err != nil {
			return invalid("That inline service item has invalid content.")
		}
		if _, ok := value.(object); !ok {
			return invalid("That inline service item has invalid content.")
		}
		return collectAssets(value, body, direct, presentations)
	default:
		return invalid("That service item has an unsupported source.")
	}
	return nil
}

func readPresentation(store *Blobs, h BlobHash, refs hashSet, budget *uint64) error {
	// Presentations are JSON documents. Bound the bytes parsed even when the blob upload
	// limit allows much larger media files.
	bad := invalid("A presentation used by this service is missing or invalid.")
	f, err := os.Open(store.Path(h))
	if err != nil {
		return bad
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := uint64(info.Size())
	if size > *budget {
		return invalid("The service uses too much presentation data.")
	}
	*budget -= size
	data, err := io.ReadAll(io.LimitReader(f, int64(size)))
	if err != nil {
		return bad
	}
	doc, err := strictJSON(data)
	if err != nil {
		return bad
	}
	id, isID := getPath(doc, "id").(string)
	if format, _ := getPath(doc, "format").(string); format != "bcog" || !isID || id == "" {
		return bad
	}
	if err := presentationFill(getPath(doc, "background"), refs); err != nil {
		return err
	}
	for _, slide := range asArray(getPath(doc, "slides")) {
		if err := presentationFill(getPath(slide, "background"), refs); err != nil {
			return err
		}
		if getPath(slide, "media") != nil {
			path, ok := getPath(slide, "media", "path").(string)
			if !ok {
				return bad
			}
			ref, err := blobRef(path)
			if err != nil {
				return err
			}
			refs[ref] = true
		}
		for _, shape := range asArray(getPath(slide, "boxes")) {
			if err := presentationFill(getPath(shape, "fill"), refs); err != nil {
				return err
			}
		}
	}
	return nil
}

func presentationFill(fill any, refs hashSet) error {
	if t, _ := getPath(fill, "type").(string); t == "image" {
		path, ok := getPath(fill, "path").(string)
		if !ok {
			return invalid("A presentation image needs a blob reference.")
		}
		h, err := blobRef(path)
		if err != nil {
			return err
		}
		refs[h] = true
	}
	return nil
}
