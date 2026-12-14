// Package docker carries the service's build file into the binary for the
// one pin it declares for the code: the qits/project-agent image every desk
// and project agent is started from (qits-3926).
//
// The pin is the Dockerfile's PROJECT_AGENT_IMAGE build argument, because an
// ARG image default in docker/ is a line qits-maintenance's bump train
// already moves when the image releases (as it moves qits-projects-daemon's
// BASE). Reading it from the embedded file keeps one source: the line the
// train edits is the version this binary launches.
package docker

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed Dockerfile
var dockerfile string

// ProjectAgentArg is the build argument that holds the pin.
const ProjectAgentArg = "PROJECT_AGENT_IMAGE"

// ProjectAgentImage is the pinned image's name without its registry host.
const ProjectAgentImage = "qits/project-agent"

// ProjectAgentVersion is the qits/project-agent version this build pins.
func ProjectAgentVersion() (string, error) {
	return projectAgentVersion(dockerfile)
}

// projectAgentVersion reads the pin out of a Dockerfile: the default of
// ARG PROJECT_AGENT_IMAGE, which must name qits/project-agent at a tag.
func projectAgentVersion(file string) (string, error) {
	found := ""
	for _, line := range strings.Split(file, "\n") {
		words := strings.Fields(line)
		if len(words) < 2 || !strings.EqualFold(words[0], "ARG") {
			continue
		}
		for _, w := range words[1:] {
			if value, ok := strings.CutPrefix(w, ProjectAgentArg+"="); ok {
				if found != "" {
					return "", fmt.Errorf("the Dockerfile declares %s twice", ProjectAgentArg)
				}
				found = value
			}
		}
	}
	if found == "" {
		return "", fmt.Errorf("the Dockerfile declares no %s default", ProjectAgentArg)
	}
	slash, colon := strings.LastIndex(found, "/"), strings.LastIndex(found, ":")
	if colon <= slash {
		return "", fmt.Errorf("%s=%s names no tag", ProjectAgentArg, found)
	}
	image, tag := unqualified(found[:colon]), found[colon+1:]
	if image != ProjectAgentImage {
		return "", fmt.Errorf("%s=%s names %s, not %s", ProjectAgentArg, found, image, ProjectAgentImage)
	}
	if tag == "" || strings.ContainsAny(tag, "$@") {
		return "", fmt.Errorf("%s=%s names no fixed version", ProjectAgentArg, found)
	}
	return tag, nil
}

// unqualified drops a registry host: a first segment carrying '.' or ':',
// or spelled localhost, as docker (and qits-maintenance) decide it.
func unqualified(image string) string {
	first, rest, ok := strings.Cut(image, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return rest
	}
	return image
}
