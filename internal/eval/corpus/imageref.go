package corpus

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const imageDigestPrefix = "@sha256:"

var (
	imageHostRE = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	imagePortRE = regexp.MustCompile(`^[0-9]+$`)
	imagePathRE = regexp.MustCompile(`^[a-z0-9._-]+(/[a-z0-9._-]+)*$`)
)

// ValidateImageRef reports whether ref names an image as a registry digest:
// <registry host[:port]>/<repository path>@sha256:<64 lowercase hex>. It
// refuses every other form; the error names ref and the rule it breaks.
func ValidateImageRef(ref string) error {
	if ref == "" {
		return imageRefError(ref, "is empty; want <registry-host>/<repository-path>@sha256:<64 lowercase hex>")
	}
	if strings.IndexFunc(ref, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return imageRefError(ref, "contains whitespace or a control character")
	}
	repo, digest, ok := strings.Cut(ref, imageDigestPrefix)
	if !ok {
		return imageRefError(ref, "has no @sha256:<digest>; a bare name or a tag (including :latest) is not accepted")
	}
	// Only the last path element can carry a tag; a colon in the host is a port.
	if strings.Contains(repo[strings.LastIndexByte(repo, '/')+1:], ":") {
		return imageRefError(ref, "has both a tag and a digest; use the digest alone")
	}
	if len(digest) != 64 {
		return imageRefError(ref, "digest is not 64 characters; want exactly 64 lowercase hex")
	}
	if strings.IndexFunc(digest, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) >= 0 {
		return imageRefError(ref, "digest has an uppercase or non-hex character; want lowercase hex")
	}
	host, path, hasSlash := strings.Cut(repo, "/")
	name, port, hasPort := strings.Cut(host, ":")
	if !hasSlash || name == "" || !(strings.Contains(name, ".") || hasPort || name == "localhost") {
		return imageRefError(ref, "has no registry host before the first /; a host has a dot or a colon, or is localhost")
	}
	if !imageHostRE.MatchString(name) || hasPort && !imagePortRE.MatchString(port) {
		return imageRefError(ref, "registry host has an invalid character; want letters, digits, dots, dashes, and an optional :port")
	}
	if !imagePathRE.MatchString(path) {
		return imageRefError(ref, "repository path is not one or more /-separated parts of lowercase letters, digits, and ._-")
	}
	return nil
}

func imageRefError(ref, rule string) error {
	return fmt.Errorf("corpus: image reference %q: %s", ref, rule)
}
