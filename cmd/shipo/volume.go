package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
)

const volumeUsage = `shipo volume add PATH [--size GB]   a replicated disk mounted at PATH (e.g. /data), kept across deploys
shipo volume list                    this service's volumes
shipo volume rm PATH --yes           unmount it and delete its data on the next deploy`

type volume struct {
	ID        string `json:"id"`
	MountPath string `json:"mountPath"`
	SizeGB    int32  `json:"sizeGb"`
}

func volumeCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(volumeUsage)
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	base := "/v1/services/" + l.ServiceID + "/volumes"
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("volume add", flag.ExitOnError)
		size := fs.Int("size", 1, "size in GB (1 to 50)")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return errors.New("usage: shipo volume add PATH [--size GB]")
		}
		var v volume
		if err := c.do("POST", base, map[string]any{"mountPath": fs.Arg(0), "sizeGb": *size}, &v); err != nil {
			return err
		}
		fmt.Printf("✓ %d GB volume at %s (2 copies on 2 servers)\n", v.SizeGB, v.MountPath)
		fmt.Println("  the service now runs 1 instance, and restarts for a few seconds on each deploy")
		fmt.Println("  mounted on the next deploy; to apply now: shipo redeploy")
		return nil
	case "list", "ls":
		var vs []volume
		if err := c.do("GET", base, nil, &vs); err != nil {
			return err
		}
		if len(vs) == 0 {
			fmt.Println("no volume: shipo volume add /data")
		}
		for _, v := range vs {
			fmt.Printf("%-24s %3d GB  %s\n", v.MountPath, v.SizeGB, v.ID)
		}
		return nil
	case "rm", "remove", "delete":
		fs := flag.NewFlagSet("volume rm", flag.ExitOnError)
		yes := fs.Bool("yes", false, "confirm: the data is deleted")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return errors.New("usage: shipo volume rm PATH --yes")
		}
		if !*yes {
			return fmt.Errorf("this deletes everything stored in %s on the next deploy: add --yes", fs.Arg(0))
		}
		if err := c.do("DELETE", base+"/"+url.PathEscape(fs.Arg(0)), nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s removed: unmounted and deleted on the next deploy (shipo redeploy)\n", fs.Arg(0))
		return nil
	}
	return errors.New(volumeUsage)
}
