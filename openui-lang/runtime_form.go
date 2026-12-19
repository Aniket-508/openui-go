package openuilang

import (
	"slices"
)

// fieldError is a form field that failed its validation rules (spec §5.4).
type fieldError struct {
	form, name string
	// binding is the $name the field is bound to: writing it clears the
	// error.
	binding string
	message string
}

// Field returns a copy of the value of the field name in form, or at page
// level when form is "" (spec §5.3).
func (r *Runtime) Field(form, name string) Value {
	return copyValue(r.field(form, name))
}

func (r *Runtime) field(form, name string) Value {
	if form == "" {
		return unwrapField(r.store.get(name))
	}
	data, ok := r.store.get(form).(*Map)
	if !ok {
		return nil
	}
	v, _ := data.Get(name)
	return unwrapField(v)
}

// SetField writes the field name of an unbound input as {value,
// componentType} (spec §5.3): under form, or at page level when form is
// "". component is the input's kind, such as "input"; "" leaves
// componentType out. It clears the field's validation error.
func (r *Runtime) SetField(form, component, name string, v Value) []Effect {
	r.budget = newBudget()
	wrapped := NewMap(2)
	wrapped.Set("value", v)
	if component != "" {
		wrapped.Set("componentType", String(component))
	}
	var fx effects
	if form == "" {
		r.setState(name, wrapped, &fx)
	} else {
		data, ok := r.store.get(form).(*Map)
		if ok {
			data = data.Clone()
		} else {
			data = NewMap(1)
		}
		data.Set(name, wrapped)
		r.setState(form, data, &fx)
	}
	r.errors = slices.DeleteFunc(r.errors, func(e fieldError) bool { return e.form == form && e.name == name })
	return r.finish(&fx)
}

// FieldError returns the validation error of the field name in form, from
// the last submit, or "" (spec §5.4).
func (r *Runtime) FieldError(form, name string) string {
	for _, e := range r.errors {
		if e.form == form && e.name == name {
			return e.message
		}
	}
	return ""
}

// Validate checks the fields of form, or the page-level fields outside any
// form when form is "", against their rules (spec §5.4). It returns the
// names of the fields that fail, in the order the tree holds them, and
// nil when all pass. Each failure stays readable with
// [Runtime.FieldError] until the field is written; the form's earlier
// errors are cleared.
//
// A host calls it before [Runtime.Act] for a control that submits a form,
// and when it returns any name, does not act and focuses the first one.
//
// The fields are found in the tree: a form is an element of a component
// named Form with a string name prop, as in the reference libraries, and a
// field is an element inside it with a string name prop and a rules prop. A
// field bound to a $name reads it; another reads its form field, or its
// value prop when unset.
func (r *Runtime) Validate(form string) []string {
	r.errors = slices.DeleteFunc(r.errors, func(e fieldError) bool { return e.form == form })
	root, _ := r.tree()
	if root == nil {
		return nil
	}
	var failed []string
	var visit func(v Value, scope string)
	visit = func(v Value, scope string) {
		switch v := v.(type) {
		case List:
			for _, item := range v {
				visit(item, scope)
			}
		case *Map:
			for _, item := range v.All() {
				visit(item, scope)
			}
		case *Element:
			name, named := v.Prop("name").(String)
			if v.Name == "Form" && named {
				scope = string(name)
			} else if rules := parseRules(v.Prop("rules")); named && len(rules) > 0 {
				if scope == form && !r.checkField(form, string(name), v, rules) {
					failed = append(failed, string(name))
				}
				return
			}
			for _, p := range v.Props.All() {
				visit(p, scope)
			}
		}
	}
	visit(root, "")
	return failed
}

func (r *Runtime) checkField(form, name string, el *Element, rules []rule) bool {
	var value Value
	binding, bound := el.Prop("value").(Binding)
	if bound {
		value = unwrapField(r.store.get(string(binding)))
	} else if value = r.field(form, name); value == nil {
		value = el.Prop("value")
	}
	msg, failed := checkRules(value, rules)
	if failed {
		r.errors = append(r.errors, fieldError{form: form, name: name, binding: string(binding), message: msg})
	}
	return !failed
}
