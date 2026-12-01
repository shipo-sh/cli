package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const volumeUsage = `shipo volume add PATH [--size GB] [--name N]   a replicated disk mounted at PATH (e.g. /data) in this service
shipo volume list                              the project's volumes: where mounted, size, how full
shipo volume resize VOL --size GB              grow it now, while mounted (never smaller)
shipo volume set VOL [--alert 80] [--auto-grow 20] [--path /data]
                                               alert at 80 % full (0: off); grow on its own up to 20 GB (0: off)
shipo volume detach VOL                        unmount it (the data stays, in the project)
shipo volume attach VOL [--path /data]         mount a detached volume into this service
shipo volume wipe VOL --yes                    start it empty (the old disk stays 7 days in the trash)
shipo volume rm VOL --yes                      delete it (its disk stays 7 days in the trash)
shipo volume trash                             disks wiped or deleted in the last 7 days
shipo volume restore DISK                      bring one back, as a new detached volume
VOL is a volume's id, name, or its mount path in this service.`

type volume struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	ServiceID     *string `json:"serviceId"`
	MountPath     string  `json:"mountPath"`
	SizeGB        int32   `json:"sizeGb"`
	AlertPercent  *int32  `json:"alertPercent"`
	AutoGrowMaxGB *int32  `json:"autoGrowMaxGb"`
	UsedBytes     *int64  `json:"usedBytes"`
	Service       *struct {
		Name string `json:"name"`
	} `json:"service"`
}

func volumeCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(volumeUsage)
	}
	c, l, err := linked()
	if err != nil {
		return err
	}
	project := "/v1/projects/" + url.PathEscape(l.Project) + "/volumes"
	// find resolves VOL: an id, a name, or a mount path in this service.
	find := func(ref string) (volume, error) {
		var vs []volume
		if err := c.do("GET", project, nil, &vs); err != nil {
			return volume{}, err
		}
		for _, v := range vs {
			if v.ID == ref || v.Name == ref || (v.MountPath == ref && v.ServiceID != nil && *v.ServiceID == l.ServiceID) {
				return v, nil
			}
		}
		return volume{}, fmt.Errorf("no volume %q in %s: shipo volume list", ref, l.Project)
	}
	one := func(fs *flag.FlagSet, usage string) (volume, error) {
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return volume{}, errors.New("usage: " + usage)
		}
		return find(fs.Arg(0))
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("volume add", flag.ExitOnError)
		size := fs.Int("size", 1, "size in GB (1 to 50)")
		name := fs.String("name", "", "name (default: from the service and the path)")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 1 {
			return errors.New("usage: shipo volume add PATH [--size GB]")
		}
		var v volume
		if err := c.do("POST", "/v1/services/"+l.ServiceID+"/volumes", map[string]any{"mountPath": fs.Arg(0), "sizeGb": *size, "name": *name}, &v); err != nil {
			return err
		}
		fmt.Printf("✓ %s: %d GB at %s (2 copies on 2 servers), alert at 80 %% full\n", v.Name, v.SizeGB, v.MountPath)
		fmt.Println("  the service now runs 1 instance and is redeployed with it")
		return nil
	case "list", "ls":
		var vs []volume
		if err := c.do("GET", project, nil, &vs); err != nil {
			return err
		}
		if len(vs) == 0 {
			fmt.Println("no volume: shipo volume add /data")
		}
		for _, v := range vs {
			where := "detached"
			if v.Service != nil {
				where = v.Service.Name + ":" + v.MountPath
			}
			used := "—"
			if v.UsedBytes != nil {
				used = fmt.Sprintf("%.1f GB (%.0f %%)", float64(*v.UsedBytes)/(1<<30), 100*float64(*v.UsedBytes)/float64(int64(v.SizeGB)<<30))
			}
			var opts []string
			if v.AlertPercent != nil {
				opts = append(opts, fmt.Sprintf("alert %d %%", *v.AlertPercent))
			}
			if v.AutoGrowMaxGB != nil {
				opts = append(opts, fmt.Sprintf("grows to %d GB", *v.AutoGrowMaxGB))
			}
			fmt.Printf("%-20s %-28s %3d GB  used %-16s %s\n", v.Name, where, v.SizeGB, used, strings.Join(opts, ", "))
		}
		return nil
	case "resize":
		fs := flag.NewFlagSet("volume resize", flag.ExitOnError)
		size := fs.Int("size", 0, "new size in GB (bigger, at most 50)")
		v, err := one(fs, "shipo volume resize VOL --size GB")
		if err != nil {
			return err
		}
		if err := c.do("PATCH", "/v1/volumes/"+v.ID, map[string]any{"sizeGb": *size}, &v); err != nil {
			return err
		}
		fmt.Printf("✓ %s is now %d GB (grown while mounted, nothing restarts)\n", v.Name, v.SizeGB)
		return nil
	case "set":
		fs := flag.NewFlagSet("volume set", flag.ExitOnError)
		alert := fs.Int("alert", -1, "alert at this % full, 50 to 99 (0: off)")
		grow := fs.Int("auto-grow", -1, "grow on its own up to this many GB (0: off)")
		path := fs.String("path", "", "new mount path (redeploys the service)")
		v, err := one(fs, "shipo volume set VOL [--alert 80] [--auto-grow 20] [--path /data]")
		if err != nil {
			return err
		}
		in := map[string]any{}
		if *alert >= 0 {
			in["alertPercent"] = *alert
		}
		if *grow >= 0 {
			in["autoGrowMaxGb"] = *grow
		}
		if *path != "" {
			in["mountPath"] = *path
		}
		if len(in) == 0 {
			return errors.New("nothing to change: --alert, --auto-grow or --path")
		}
		if err := c.do("PATCH", "/v1/volumes/"+v.ID, in, &v); err != nil {
			return err
		}
		fmt.Printf("✓ %s updated\n", v.Name)
		return nil
	case "detach":
		v, err := one(flag.NewFlagSet("volume detach", flag.ExitOnError), "shipo volume detach VOL")
		if err != nil {
			return err
		}
		if err := c.do("DELETE", "/v1/volumes/"+v.ID+"/service", nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ %s detached: the service is redeployed without it; the data stays (shipo volume attach)\n", v.Name)
		return nil
	case "attach":
		fs := flag.NewFlagSet("volume attach", flag.ExitOnError)
		path := fs.String("path", "", "mount path (default: its last one)")
		v, err := one(fs, "shipo volume attach VOL [--path /data]")
		if err != nil {
			return err
		}
		in := map[string]any{"serviceId": l.ServiceID}
		if *path != "" {
			in["mountPath"] = *path
		}
		if err := c.do("PUT", "/v1/volumes/"+v.ID+"/service", in, &v); err != nil {
			return err
		}
		fmt.Printf("✓ %s mounted at %s in %s: the service is redeployed with it\n", v.Name, v.MountPath, l.Service)
		return nil
	case "wipe", "rm", "remove", "delete":
		fs := flag.NewFlagSet("volume "+args[0], flag.ExitOnError)
		yes := fs.Bool("yes", false, "confirm")
		v, err := one(fs, "shipo volume "+args[0]+" VOL --yes")
		if err != nil {
			return err
		}
		wipe := args[0] == "wipe"
		if !*yes {
			if wipe {
				return fmt.Errorf("%s starts empty (its data stays 7 days in the trash): add --yes", v.Name)
			}
			return fmt.Errorf("%s is deleted (its data stays 7 days in the trash): add --yes", v.Name)
		}
		if wipe {
			err = c.do("POST", "/v1/volumes/"+v.ID+"/wipe", nil, nil)
		} else {
			err = c.do("DELETE", "/v1/volumes/"+v.ID, nil, nil)
		}
		if err != nil {
			return err
		}
		fmt.Printf("✓ %s %s; the old disk can be restored for 7 days: shipo volume trash\n", v.Name, map[bool]string{true: "wiped", false: "deleted"}[wipe])
		return nil
	case "trash":
		var ts []struct {
			ID          string    `json:"id"`
			Name        string    `json:"name"`
			SizeGB      int32     `json:"sizeGb"`
			Reason      string    `json:"reason"`
			TrashedAt   time.Time `json:"trashedAt"`
			PurgedAfter time.Time `json:"purgedAfter"`
		}
		if err := c.do("GET", project+"/trash", nil, &ts); err != nil {
			return err
		}
		if len(ts) == 0 {
			fmt.Println("the trash is empty")
		}
		for _, t := range ts {
			fmt.Printf("%-28s %-20s %3d GB  %s %s, purged %s\n", t.ID, t.Name, t.SizeGB, t.Reason, t.TrashedAt.Local().Format("Jan 2 15:04"),
				t.PurgedAfter.Local().Format("Jan 2 15:04"))
		}
		return nil
	case "restore":
		if len(args) != 2 {
			return errors.New("usage: shipo volume restore DISK (from shipo volume trash)")
		}
		var v volume
		if err := c.do("POST", project+"/trash/"+url.PathEscape(args[1])+"/restore", nil, &v); err != nil {
			return err
		}
		fmt.Printf("✓ restored as %s (%s), detached: shipo volume attach %s\n", v.Name, v.ID, v.ID)
		return nil
	}
	return errors.New(volumeUsage)
}
