package relations

import (
	"sort"
	"strings"
)

// Type is one kind of relation of the fixed catalogue. A relation is read from its source as Label
// ("this record belongs to that collection") and from its target as Inverse ("that collection has this
// record"). A symmetric type reads the same in both directions and is stored once: adding it the other
// way round finds the relation that is already there.
type Type struct {
	Name      string
	Label     string
	Inverse   string
	Symmetric bool
	// Description says in one line when to use the type; the tool descriptions and docs/relations.md
	// repeat it.
	Description string
	// ServerOnly marks a type that Atrium writes itself; tools may neither add nor remove it.
	ServerOnly bool
}

// catalogue is the fixed list of types. A new type is a change of the code and of docs/relations.md, so
// that every instance and every assistant means the same by it.
var catalogue = []Type{
	{Name: "belongs_to", Label: "belongs to", Inverse: "has",
		Description: "the source is a part or a member of the target (a contact of a customer, a device of a location)"},
	{Name: "contact_of", Label: "is contact of", Inverse: "has contact",
		Description: "the source is a person to talk to about the target"},
	{Name: "contract_of", Label: "is contract of", Inverse: "has contract",
		Description: "the source is a contract or an agreement about the target"},
	{Name: "describes", Label: "describes", Inverse: "is described by",
		Description: "the source (usually an entry) explains, documents or assesses the target"},
	{Name: "evidence_for", Label: "is evidence for", Inverse: "is backed by",
		Description: "the source supports a statement or a decision in the target"},
	{Name: "related_to", Label: "is related to", Inverse: "is related to", Symmetric: true,
		Description: "the two belong together without a direction; use a more exact type where one fits"},
	// Written when an entry is stored with replaces: the summary is the source, each entry it replaced a target.
	{Name: TypeDerivedFrom, Label: "is derived from", Inverse: "was summarised in", ServerOnly: true,
		Description: "the source is a summary of the target, which it replaced"},
}

// TypeDerivedFrom is the type of the relation between a summary and the entries it replaced.
const TypeDerivedFrom = "derived_from"

// Types returns the catalogue in a stable order.
func Types() []Type {
	out := make([]Type, len(catalogue))
	copy(out, catalogue)
	return out
}

func lookupType(name string) (Type, bool) {
	for _, t := range catalogue {
		if t.Name == name {
			return t, true
		}
	}
	return Type{}, false
}

// TypeNames lists the names of the catalogue, comma-separated.
func TypeNames() string { return typeNames(false) }

// WritableTypeNames lists the types tools may add or remove.
func WritableTypeNames() string { return typeNames(true) }

func typeNames(writable bool) string {
	var names []string
	for _, t := range catalogue {
		if !writable || !t.ServerOnly {
			names = append(names, t.Name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// LabelFrom returns how a relation of the type reads from one of its ends: from the source (outgoing) the
// label, from the target the inverse.
func LabelFrom(typ string, outgoing bool) string {
	t, ok := lookupType(typ)
	if !ok {
		return typ
	}
	if outgoing {
		return t.Label
	}
	return t.Inverse
}
