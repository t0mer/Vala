package arr

import "strings"

// With several instances of a service, arr-mcp names each as "radarr/Kids" in
// its answers, and takes the two parts apart as arguments.

// TypeOf returns the service of an instance id: "radarr" for "radarr/Kids".
func TypeOf(id string) string {
	service, _, _ := strings.Cut(id, "/")
	return service
}

// target puts the service and instance of an id into a tool's arguments.
func target(args map[string]any, id string) map[string]any {
	service, instance, named := strings.Cut(id, "/")
	args["service"] = service
	if named {
		args["instance"] = instance
	}
	return args
}
