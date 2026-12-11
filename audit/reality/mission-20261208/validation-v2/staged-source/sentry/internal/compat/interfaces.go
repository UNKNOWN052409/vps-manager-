// Package compat provides the compatibility layer for Fabric Runtime.
// Ensures backward compatibility across API versions, protocol versions,
// and module interface changes. Allows older clients to communicate
// with newer agents and vice versa.
package compat

import (
	"context"
	"fmt"
)

// ProtocolVersion describes a supported protocol version.
type ProtocolVersion struct {
	Major int
	Minor int
	Patch int
}

// String returns the version string (e.g., "1.2.3").
func (v ProtocolVersion) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// Compare returns -1, 0, or 1.
func (v ProtocolVersion) Compare(other ProtocolVersion) int {
	switch {
	case v.Major != other.Major:
		if v.Major < other.Major {
			return -1
		}
		return 1
	case v.Minor != other.Minor:
		if v.Minor < other.Minor {
			return -1
		}
		return 1
	case v.Patch != other.Patch:
		if v.Patch < other.Patch {
			return -1
		}
		return 1
	default:
		return 0
	}
}

// CompatibilityLayer handles version negotiation and message translation.
type CompatibilityLayer interface {
	// Negotiate determines the highest mutually supported version.
	Negotiate(ctx context.Context, clientVersions []ProtocolVersion) (*ProtocolVersion, error)

	// Translate converts a message from one version to another.
	Translate(ctx context.Context, msg []byte, from, to ProtocolVersion) ([]byte, error)

	// SupportsVersion checks if a version is supported.
	SupportsVersion(v ProtocolVersion) bool

	// SupportedVersions returns all supported protocol versions.
	SupportedVersions() []ProtocolVersion
}

// Translator translates messages between protocol versions.
type Translator interface {
	// TranslateRequest converts an incoming request to the current version.
	TranslateRequest(ctx context.Context, msg []byte, from ProtocolVersion) ([]byte, error)

	// TranslateResponse converts an outgoing response to the target version.
	TranslateResponse(ctx context.Context, msg []byte, to ProtocolVersion) ([]byte, error)
}

// LayerImpl implements the CompatibilityLayer interface.
type LayerImpl struct {
	supported   []ProtocolVersion
	translators map[ProtocolVersion]Translator
}

// NewLayer creates a compatibility layer.
func NewLayer() *LayerImpl {
	return &LayerImpl{
		supported: []ProtocolVersion{
			{Major: 1, Minor: 0, Patch: 0},
		},
		translators: make(map[ProtocolVersion]Translator),
	}
}

// Negotiate determines the highest mutually supported version.
func (l *LayerImpl) Negotiate(ctx context.Context, clientVersions []ProtocolVersion) (*ProtocolVersion, error) {
	for _, cv := range clientVersions {
		for _, sv := range l.supported {
			if cv.Compare(sv) == 0 {
				return &cv, nil
			}
		}
	}

	// Fallback: find closest supported version
	var best ProtocolVersion
	found := false
	for _, cv := range clientVersions {
		for _, sv := range l.supported {
			if cv.Major == sv.Major {
				if !found || cv.Minor > best.Minor {
					best = sv
					found = true
				}
			}
		}
	}

	if found {
		return &best, nil
	}

	return nil, fmt.Errorf("compat: no compatible version found")
}

// Translate converts a message from one version to another.
func (l *LayerImpl) Translate(ctx context.Context, msg []byte, from, to ProtocolVersion) ([]byte, error) {
	if from.Compare(to) == 0 {
		return msg, nil
	}

	// First translate to current version, then to target
	translator, ok := l.translators[from]
	if !ok {
		return msg, nil // no translator needed
	}

	current := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	translated, err := translator.TranslateRequest(ctx, msg, from)
	if err != nil {
		return nil, err
	}

	if to.Compare(current) != 0 {
		if outTranslator, ok := l.translators[to]; ok {
			return outTranslator.TranslateResponse(ctx, translated, to)
		}
	}

	return translated, nil
}

// SupportsVersion checks if a version is supported.
func (l *LayerImpl) SupportsVersion(v ProtocolVersion) bool {
	for _, sv := range l.supported {
		if v.Compare(sv) == 0 {
			return true
		}
	}
	return false
}

// SupportedVersions returns all supported protocol versions.
func (l *LayerImpl) SupportedVersions() []ProtocolVersion {
	out := make([]ProtocolVersion, len(l.supported))
	copy(out, l.supported)
	return out
}
