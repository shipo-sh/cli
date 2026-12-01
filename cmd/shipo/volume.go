package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

const volumeUsage = `shipo volume add PATH [--size GB] [--name N]   a replicated disk mounted at PATH (e.g. /data) in this service
shipo volume list                              the project's volumes: where mounted, size, how full
shipo volume resize VOL --size GB              grow it now, while mounted (never smaller)
shipo volume set VOL [--alert 80] [--auto-grow 20] [--path /data] [--backups daily,weekly,monthly|none]
                                               alert at 80 % full (0: off); grow on its own up to 20 GB (0: off);
                                               backups kept 7 days (daily), 4 weeks (weekly), 3 months (monthly)
shipo volume backup VOL                        copy it now to Object Storage (kept until deleted, 10 at most)
shipo volume backups VOL                       its backups
shipo volume backup-rm VOL BACKUP --yes        delete a backup
shipo volume files VOL [FOLDER]                its files (read only)
shipo volume get VOL FILE [-o OUT]             download a file (- prints it)
shipo volume detach VOL                        unmount it (the data stays, in the project)
shipo volume attach VOL [--path /data]         mount a detached volume into this service
shipo volume wipe VOL --yes                    start it empty (the old disk stays 7 days in the trash)
shipo volume rm VOL --yes                      delete it (its disk stays 7 days in the trash)
shipo volume trash                             disks wiped or deleted in the last 7 days
shipo volume restore DISK                      bring one back, as a new detached volume
shipo volume restore VOL --backup BACKUP       a backup, as a new detached volume (VOL itself is untouched)
VOL is a volume's id, name, or its mount path in this service.`

type volume struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ServiceID      *string  `json:"serviceId"`
	MountPath      string   `json:"mountPath"`
	SizeGB         int32    `json:"sizeGb"`
	AlertPercent   *int32   `json:"alertPercent"`
	AutoGrowMaxGB  *int32   `json:"autoGrowMaxGb"`
	UsedBytes      *int64   `json:"usedBytes"`
	BackupSchedule []string `json:"backupSchedule"`
	RestoringFrom  *string  `json:"restoringFrom"`
	Service        *struct {
		Name string `json:"name"`
	} `json:"service"`
}

type backup struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Status    string     `json:"status"`
	SizeBytes *int64     `json:"sizeBytes"`
	Error     *string    `json:"error"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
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
			if len(v.BackupSchedule) > 0 {
				opts = append(opts, "backups "+strings.Join(v.BackupSchedule, "+"))
			}
			if v.RestoringFrom != nil {
				opts = append(opts, "restoring…")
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
		backups := fs.String("backups", "", "scheduled backups: daily,weekly,monthly or none")
		v, err := one(fs, "shipo volume set VOL [--alert 80] [--auto-grow 20] [--path /data] [--backups daily,weekly]")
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
		if *backups != "" {
			sched := []string{}
			if *backups != "none" {
				sched = strings.Split(*backups, ",")
			}
			in["backupSchedule"] = sched
		}
		if len(in) == 0 {
			return errors.New("nothing to change: --alert, --auto-grow, --path or --backups")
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
	case "files":
		fs := flag.NewFlagSet("volume files", flag.ExitOnError)
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() < 1 || fs.NArg() > 2 {
			return errors.New("usage: shipo volume files VOL [FOLDER]")
		}
		v, err := find(fs.Arg(0))
		if err != nil {
			return err
		}
		var out struct {
			Path    string `json:"path"`
			Entries []struct {
				Name       string    `json:"name"`
				Type       string    `json:"type"`
				Size       int64     `json:"size"`
				ModifiedAt time.Time `json:"modifiedAt"`
			} `json:"entries"`
			Truncated bool `json:"truncated"`
		}
		if err := c.do("GET", "/v1/volumes/"+v.ID+"/files?path="+url.QueryEscape(fs.Arg(1)), nil, &out); err != nil {
			return err
		}
		for _, e := range out.Entries {
			name, size := e.Name, humanBytes(int(e.Size))
			if e.Type == "dir" {
				name, size = name+"/", ""
			}
			fmt.Printf("%10s  %s  %s\n", size, e.ModifiedAt.Local().Format("Jan 2 15:04"), name)
		}
		if len(out.Entries) == 0 {
			fmt.Println("(empty)")
		}
		if out.Truncated {
			fmt.Println("… the first 1000 only")
		}
		return nil
	case "get":
		fs := flag.NewFlagSet("volume get", flag.ExitOnError)
		to := fs.String("o", "", "where to write it (default: its name here; - prints it)")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 2 {
			return errors.New("usage: shipo volume get VOL FILE [-o OUT]")
		}
		v, err := find(fs.Arg(0))
		if err != nil {
			return err
		}
		dest := *to
		if dest == "" {
			dest = path.Base(fs.Arg(1))
		}
		var w io.Writer = os.Stdout
		if dest != "-" {
			if _, err := os.Stat(dest); err == nil {
				return fmt.Errorf("%s already exists here: -o another name", dest)
			}
			f, err := os.Create(dest)
			if err != nil {
				return err
			}
			defer f.Close()
			w = f
		}
		n, err := c.download("/v1/volumes/"+v.ID+"/files/download?path="+url.QueryEscape(fs.Arg(1)), w)
		if err != nil {
			if dest != "-" {
				os.Remove(dest)
			}
			return err
		}
		if dest != "-" {
			fmt.Printf("✓ %s (%s)\n", dest, humanBytes(int(n)))
		}
		return nil
	case "backup":
		v, err := one(flag.NewFlagSet("volume backup", flag.ExitOnError), "shipo volume backup VOL")
		if err != nil {
			return err
		}
		var b backup
		if err := c.do("POST", "/v1/volumes/"+v.ID+"/backups", nil, &b); err != nil {
			return err
		}
		fmt.Printf("✓ backing up %s (%s): ready in a minute or so, see shipo volume backups %s\n", v.Name, b.ID, v.Name)
		return nil
	case "backups":
		v, err := one(flag.NewFlagSet("volume backups", flag.ExitOnError), "shipo volume backups VOL")
		if err != nil {
			return err
		}
		var bs []backup
		if err := c.do("GET", "/v1/volumes/"+v.ID+"/backups", nil, &bs); err != nil {
			return err
		}
		if len(bs) == 0 {
			fmt.Printf("no backup of %s: shipo volume backup %s, or shipo volume set %s --backups daily\n", v.Name, v.Name, v.Name)
		}
		for _, b := range bs {
			size, kept := "", "kept until deleted"
			if b.SizeBytes != nil {
				size = fmt.Sprintf("%.1f MB", float64(*b.SizeBytes)/(1<<20))
			}
			if b.ExpiresAt != nil {
				kept = "kept until " + b.ExpiresAt.Local().Format("Jan 2")
			}
			if b.Error != nil {
				kept = *b.Error
			}
			fmt.Printf("%-20s %-8s %-8s %s  %9s  %s\n", b.ID, b.Kind, b.Status, b.CreatedAt.Local().Format("Jan 2 15:04"), size, kept)
		}
		return nil
	case "backup-rm":
		fs := flag.NewFlagSet("volume backup-rm", flag.ExitOnError)
		yes := fs.Bool("yes", false, "confirm")
		fs.Parse(reorder(fs, args[1:]))
		if fs.NArg() != 2 {
			return errors.New("usage: shipo volume backup-rm VOL BACKUP --yes")
		}
		v, err := find(fs.Arg(0))
		if err != nil {
			return err
		}
		if !*yes {
			return fmt.Errorf("the backup %s of %s is deleted for good: add --yes", fs.Arg(1), v.Name)
		}
		if err := c.do("DELETE", "/v1/volumes/"+v.ID+"/backups/"+url.PathEscape(fs.Arg(1)), nil, nil); err != nil {
			return err
		}
		fmt.Printf("✓ backup %s deleted\n", fs.Arg(1))
		return nil
	case "restore":
		fs := flag.NewFlagSet("volume restore", flag.ExitOnError)
		from := fs.String("backup", "", "restore this backup of VOL (shipo volume backups VOL)")
		name := fs.String("name", "", "name of the new volume")
		fs.Parse(reorder(fs, args[1:]))
		if *from != "" {
			if fs.NArg() != 1 {
				return errors.New("usage: shipo volume restore VOL --backup BACKUP [--name N]")
			}
			v, err := find(fs.Arg(0))
			if err != nil {
				return err
			}
			var nv volume
			if err := c.do("POST", "/v1/volumes/"+v.ID+"/backups/"+url.PathEscape(*from)+"/restore", map[string]any{"name": *name}, &nv); err != nil {
				return err
			}
			fmt.Printf("✓ restoring into %s (%s), detached; %s is untouched: shipo volume attach %s\n", nv.Name, nv.ID, v.Name, nv.Name)
			return nil
		}
		args = append([]string{"restore"}, fs.Args()...)
		if len(args) != 2 {
			return errors.New("usage: shipo volume restore DISK (from shipo volume trash), or shipo volume restore VOL --backup BACKUP")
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
