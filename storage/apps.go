package storage

import (
	"cmp"
	"path"
	"slices"
	"strings"
)

// Item is a part of an app: a folder, a file, or something without a path, such
// as Docker's images.
type Item struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Path string `json:"path,omitempty"`
	Dir  bool   `json:"dir,omitempty"`
	// Parts are largest first and add up to Size. There are none if nothing
	// inside is large enough to list.
	Parts []Item `json:"parts,omitempty"`
}

type App struct {
	Item           // Path is its largest location
	Paths []string `json:"paths"`
}

const (
	docker     = "Docker"
	installed  = "Installed software"
	containerd = "/var/lib/containerd"
	layersName = "Image and container layers"
)

// known are the usual locations. Anything else directly in /opt or /var/lib is
// an app of that name.
var known = map[string]string{
	"/var/lib/docker": docker, containerd: docker, "/var/lib/containers": "Podman",
	"/var/lib/mysql": "MySQL or MariaDB", "/var/lib/postgresql": "PostgreSQL", "/var/lib/pgsql": "PostgreSQL",
	"/var/lib/mongodb": "MongoDB", "/var/lib/mongo": "MongoDB", "/var/lib/redis": "Redis", "/var/lib/elasticsearch": "Elasticsearch",
	"/var/www": "Websites", "/var/log": "Logs", "/var/cache": "Caches", "/tmp": "Temporary files", "/var/tmp": "Temporary files",
	"/var/mail": "Mail", "/var/spool/mail": "Mail", "/var/vmail": "Mail",
	"/snap": "Snaps", "/var/snap": "Snaps", "/var/lib/snapd": "Snaps",
	"/swapfile": "Swap file", "/swap.img": "Swap file", "/swap": "Swap file", "/var/swap": "Swap file",
	"/usr": installed, "/boot": installed, "/bin": installed, "/sbin": installed, "/lib": installed, "/lib64": installed,
	"/var/lib/dpkg": installed, "/var/lib/apt": installed, "/var/lib/rpm": installed, "/var/lib/dnf": installed,
	"/usr/local": "Software installed by hand", "/root": "Home of root",
}

// owner names the app that p belongs to, looking at the closest location first.
func owner(p, root, dockerRoot string) string {
	for ; p != "/"; p = path.Dir(p) {
		if p == dockerRoot {
			return docker
		}
		if name := known[p]; name != "" {
			return name
		}
		switch dir, name := path.Split(p); dir {
		case "/home/":
			return "Home of " + name
		case "/opt/", "/var/lib/":
			return name
		}
	}
	if root == "/" {
		return "Other files"
	}
	return "Files in " + root
}

// group divides everything found among apps, without counting anything twice.
func group(f found) []App {
	places := map[string][]Item{} // app -> its locations
	for _, t := range f.trees {
		for name, items := range t.places(f) {
			places[name] = append(places[name], items...)
		}
	}
	if total(places[docker]) == 0 && total(f.docker) > 0 { // not readable for this user
		places[docker] = []Item{{Name: f.dockerRoot, Size: total(f.docker), Path: f.dockerRoot, Dir: true, Parts: f.docker}}
	} else {
		explainLayers(places[docker], f)
	}

	out := []App{}
	for name, all := range places {
		slices.SortFunc(all, bySize)
		a := App{Item: Item{Name: name, Size: total(all), Path: all[0].Path, Dir: all[0].Dir, Parts: all}}
		if a.Size == 0 {
			continue
		}
		for _, p := range all {
			a.Paths = append(a.Paths, p.Path)
		}
		if len(all) == 1 {
			a.Parts = all[0].Parts
		}
		// Packages say more than /usr/lib does, unless much there is not theirs.
		if n := total(f.packages); name == installed && n <= a.Size && n*10 >= a.Size*8 {
			large := slices.DeleteFunc(slices.Clone(f.packages), func(i Item) bool { return i.Size < 1<<20 })
			a.Parts = withRest(large, a.Size, Item{Name: "Smaller packages and other files", Path: a.Path, Dir: true})
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b App) int { return bySize(a.Item, b.Item) })
	return out
}

// places finds where apps begin in a filesystem, and what is inside each place.
func (t tree) places(f found) map[string][]Item {
	// size becomes what is in a folder without the places inside it that belong
	// to other apps.
	size, inside, names := map[string]int64{}, map[string][]string{}, map[string]string{}
	for p, e := range t.entries {
		size[p], names[p] = e.size, owner(p, t.root, f.dockerRoot)
	}
	starts := func(p string) bool {
		up, ok := names[path.Dir(p)]
		return p == t.root || !ok || up != names[p]
	}
	for p, e := range t.entries {
		if !starts(p) {
			inside[path.Dir(p)] = append(inside[path.Dir(p)], p)
			continue
		}
		for q := p; q != t.root && q != "/"; {
			q = path.Dir(q)
			if _, ok := size[q]; !ok {
				continue
			}
			size[q] -= e.size
			if starts(q) {
				break
			}
		}
	}

	var item func(p, name string) Item
	item = func(p, name string) Item {
		i := Item{Name: name, Size: max(0, size[p]), Path: p, Dir: t.entries[p].dir}
		for _, q := range inside[p] {
			// Go straight to a folder that holds nearly everything in this one.
			for again := true; again; {
				again = false
				for _, r := range inside[q] {
					if size[r]*20 >= size[q]*19 {
						q, again = r, true
						break
					}
				}
			}
			i.Parts = append(i.Parts, item(q, f.label(p, q)))
		}
		if len(i.Parts) > 0 {
			i.Parts = withRest(i.Parts, i.Size, Item{Name: "Smaller files and folders", Path: p, Dir: true})
		}
		return i
	}
	found := map[string][]Item{}
	for p := range t.entries {
		if starts(p) {
			found[names[p]] = append(found[names[p]], item(p, p))
		}
	}
	return found
}

// label is what to call p inside the folder up.
func (f found) label(up, p string) string {
	if up == f.dockerRoot {
		if strings.HasPrefix(p, up+"/containerd") {
			return layersName
		}
		switch path.Base(p) {
		case "overlay2":
			return layersName
		case "volumes":
			return "Volumes"
		case "containers":
			return "Container logs and settings"
		}
	}
	name := strings.TrimPrefix(strings.TrimPrefix(p, up), "/")
	if f.dockerRoot != "" && strings.HasPrefix(p, f.dockerRoot+"/containers/") {
		// Containers are kept under their IDs.
		id, log := strings.CutSuffix(path.Base(p), "-json.log")
		if known := f.containers[id]; known != "" && log {
			return known + " log"
		} else if known != "" {
			return known
		}
	}
	return name
}

// explainLayers replaces the unreadable names of Docker's layer folders with
// Docker's own figures.
func explainLayers(places []Item, f found) {
	var layers *Item
	consider := func(i *Item) {
		if layers == nil || i.Size > layers.Size {
			layers = i
		}
	}
	for i := range places {
		switch places[i].Path {
		case containerd:
			consider(&places[i])
		case f.dockerRoot:
			for j := range places[i].Parts {
				if places[i].Parts[j].Name == layersName {
					consider(&places[i].Parts[j])
				}
			}
		}
	}
	figures := slices.DeleteFunc(slices.Clone(f.docker), func(i Item) bool { return strings.Contains(i.Name, "Volumes") })
	if layers == nil || len(figures) == 0 {
		return
	}
	slices.SortFunc(figures, bySize)
	if over := total(figures) - layers.Size; over > layers.Size/50 {
		return // Docker counts something else, so the folders say more
	} else if over > 0 {
		figures[0].Size -= over // Docker rounds
	}
	layers.Parts = withRest(figures, layers.Size, Item{Name: "Not listed by Docker", Path: layers.Path, Dir: true})
}

func bySize(a, b Item) int {
	return cmp.Or(cmp.Compare(b.Size, a.Size), cmp.Compare(a.Name, b.Name))
}

// withRest sorts parts and adds what is missing to size.
func withRest(parts []Item, size int64, rest Item) []Item {
	if rest.Size = size - total(parts); rest.Size > 0 {
		parts = append(parts, rest)
	}
	slices.SortFunc(parts, bySize)
	return parts
}

func total(items []Item) (n int64) {
	for _, i := range items {
		n += i.Size
	}
	return n
}
