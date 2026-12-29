// Package restaurant has the menus of the restaurants and the orders that they
// have to answer.
package restaurant

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrNotFound means that the restaurant is not registered.
var ErrNotFound = errors.New("restaurant not found")

const maxNameLength = 200

var validID = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// ValidationError points to the invalid field.
type ValidationError struct {
	Field, Problem string
}

func (e *ValidationError) Error() string { return e.Field + " " + e.Problem }

// Location is a point on the map, in degrees.
type Location struct {
	Latitude, Longitude float64
}

// Restaurant registers itself: its ID is the subject of its token.
type Restaurant struct {
	ID       string
	Name     string
	Location Location
}

// Validate returns a *ValidationError if a field cannot be saved.
func (r Restaurant) Validate() error {
	location := r.Location
	switch {
	case !validID.MatchString(r.ID):
		return invalidID("restaurant_id")
	// Negated so that NaN is refused too.
	case !(location.Latitude >= -90 && location.Latitude <= 90):
		return &ValidationError{Field: "latitude", Problem: "must be between -90 and 90"}
	case !(location.Longitude >= -180 && location.Longitude <= 180):
		return &ValidationError{Field: "longitude", Problem: "must be between -180 and 180"}
	}
	return validateName(r.Name)
}

// ValidID tells whether a restaurant or an item may have this ID.
func ValidID(id string) bool { return validID.MatchString(id) }

func invalidID(field string) error {
	return &ValidationError{Field: field, Problem: "must have from 1 to 64 of a-z, 0-9 and -"}
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > maxNameLength ||
		!utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return &ValidationError{Field: "name", Problem: "must have from 1 to 200 bytes of text"}
	}
	return nil
}
