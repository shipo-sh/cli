package main

import (
	"errors"
	"fmt"
)

func serviceCmd(args []string) error {
	c, l, err := linked()
	if err != nil {
		return err
	}
	var svcs []service
	if err := c.do("GET", "/v1/projects/"+l.Project+"/services", nil, &svcs); err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		for _, s := range svcs {
			mark := "  "
			if s.ID == l.ServiceID {
				mark = "→ "
			}
			fmt.Printf("%s%-16s %-8s %s\n", mark, s.Slug, s.Kind, s.where())
		}
		return nil
	}
	if (args[0] == "rm" || args[0] == "delete") && (len(args) != 3 || args[2] != "--yes") {
		return errors.New("usage: shipo service rm NAME --yes (deletes its instances, domains and previews)")
	}
	if (args[0] == "rm" || args[0] == "delete") && len(args) == 3 {
		for _, s := range svcs {
			if s.Slug != args[1] {
				continue
			}
			if err := c.do("DELETE", "/v1/services/"+s.ID, nil, nil); err != nil {
				return err
			}
			fmt.Printf("✓ %s is being deleted with its instances, domains and previews (databases and volumes stay in the project)\n", s.Slug)
			if s.ID == l.ServiceID {
				fmt.Println("  this folder was linked to it: shipo init to link it again")
			}
			return nil
		}
		return fmt.Errorf("no service %s in %s (shipo service list)", args[1], l.Project)
	}
	return errors.New("usage: shipo service [list] | shipo service rm NAME --yes")
}
