package main

import (
	"encoding/json"
	"strings"
)

// roleName reads a role as the API sends it: an object {"id", "name"} (Pilo's roles) or, from
// older servers, a plain string. It keeps the name, lower-cased ("owner", "admin", "member").
type roleName string

func (r *roleName) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*r = roleName(s)
		return nil
	}
	var o struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	n := o.Name
	if n == "" {
		n = o.ID
	}
	*r = roleName(strings.ToLower(n))
	return nil
}
