package main

import (
	"errors"
	"fmt"
)

// projectCmd: shipo project rm NAME --yes. The project stops at once and can be restored for 7
// days; an agent's key waits for a person's approval.
func projectCmd(args []string) error {
	if len(args) < 2 || (args[0] != "rm" && args[0] != "delete") {
		return errors.New("usage: shipo project rm NAME --yes")
	}
	yes := false
	name := ""
	for _, a := range args[1:] {
		if a == "--yes" {
			yes = true
		} else if name == "" {
			name = a
		}
	}
	if !yes {
		return fmt.Errorf("this stops all of %s (its services, databases and volumes; restorable for 7 days): add --yes", name)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if err := c.do("DELETE", "/v1/projects/"+name, map[string]string{"confirm": name}, nil); err != nil {
		return err
	}
	fmt.Printf("✓ %s deleted: restorable for 7 days\n", name)
	return nil
}
