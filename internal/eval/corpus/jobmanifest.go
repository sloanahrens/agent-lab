package corpus

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v4"
)

// isContainerListKey reports whether key names a sequence of containers.
func isContainerListKey(key string) bool {
	switch key {
	case "containers", "initContainers", "ephemeralContainers":
		return true
	}
	return false
}

// CheckJobManifest refuses a Kubernetes manifest whose container images are not
// registry digests or whose imagePullPolicy cannot pull. It decodes each YAML
// document, so the spacing, quoting and flow style the YAML parser accepts read
// the same, and returns the first problem in file order with the 1-based line
// of the value at fault. A YAML anchor, alias or merge key is refused outright:
// each can supply a container, a container list or a field from elsewhere in
// the file, and a corpus manifest is written by hand and never needs one. A
// digest image with no imagePullPolicy is accepted: the Kubernetes default is
// IfNotPresent. A manifest with no container at all names nothing to check and
// is refused.
func CheckJobManifest(manifest []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(manifest))
	sawContainer := false
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("corpus: manifest is not valid YAML: %w", err)
		}
		if err := refuseIndirection(&doc); err != nil {
			return err
		}
		found, err := checkManifestNode(&doc, make(map[*yaml.Node]bool))
		sawContainer = sawContainer || found
		if err != nil {
			return err
		}
	}
	if !sawContainer {
		return errors.New("corpus: manifest has no container image line")
	}
	return nil
}

// refuseIndirection refuses the first anchor, alias or merge key in n, in file
// order, naming its line: the container walk below reads only what is written
// in place.
func refuseIndirection(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return fmt.Errorf("corpus: manifest line %d: YAML alias *%s: a job manifest may not use anchors, aliases or merge keys", n.Line, n.Value)
	case n.Anchor != "":
		return fmt.Errorf("corpus: manifest line %d: YAML anchor &%s: a job manifest may not use anchors, aliases or merge keys", n.Line, n.Anchor)
	case n.Kind == yaml.ScalarNode && n.Tag == "!!merge":
		return fmt.Errorf("corpus: manifest line %d: YAML merge key: a job manifest may not use anchors, aliases or merge keys", n.Line)
	}
	for _, c := range n.Content {
		if err := refuseIndirection(c); err != nil {
			return err
		}
	}
	return nil
}

// checkManifestNode walks n in file order, checks every container it holds and
// reports whether it saw one. seen stops a walk an alias would otherwise cycle.
func checkManifestNode(n *yaml.Node, seen map[*yaml.Node]bool) (bool, error) {
	if n == nil || seen[n] {
		return false, nil
	}
	seen[n] = true
	switch n.Kind {
	case yaml.AliasNode:
		return checkManifestNode(n.Alias, seen)
	case yaml.MappingNode:
		return checkManifestMapping(n, seen)
	case yaml.SequenceNode, yaml.DocumentNode:
		return checkManifestChildren(n.Content, seen)
	}
	return false, nil
}

func checkManifestChildren(nodes []*yaml.Node, seen map[*yaml.Node]bool) (bool, error) {
	saw := false
	for _, n := range nodes {
		found, err := checkManifestNode(n, seen)
		saw = saw || found
		if err != nil {
			return saw, err
		}
	}
	return saw, nil
}

// checkManifestMapping checks a container list when it meets one and otherwise
// walks both sides of each pair, so the first problem in file order wins.
func checkManifestMapping(n *yaml.Node, seen map[*yaml.Node]bool) (bool, error) {
	saw := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], n.Content[i+1]
		if key.Kind == yaml.ScalarNode && isContainerListKey(key.Value) && val.Kind == yaml.SequenceNode {
			for _, item := range val.Content {
				if item.Kind != yaml.MappingNode {
					continue
				}
				saw = true
				if err := checkContainer(item); err != nil {
					return saw, err
				}
				found, err := checkManifestNode(item, seen)
				saw = saw || found
				if err != nil {
					return saw, err
				}
			}
			continue
		}
		for _, child := range []*yaml.Node{key, val} {
			found, err := checkManifestNode(child, seen)
			saw = saw || found
			if err != nil {
				return saw, err
			}
		}
	}
	return saw, nil
}

// checkContainer refuses a container whose image is not a digest, whose image
// is not a scalar, or whose imagePullPolicy cannot pull.
func checkContainer(c *yaml.Node) error {
	hasImage := false
	for i := 0; i+1 < len(c.Content); i += 2 {
		key, val := c.Content[i], c.Content[i+1]
		if key.Kind == yaml.ScalarNode && key.Value == "image" && val.Kind == yaml.ScalarNode {
			hasImage = true
		}
	}
	if !hasImage {
		return fmt.Errorf("corpus: manifest line %d: container has no image", c.Line)
	}
	for i := 0; i+1 < len(c.Content); i += 2 {
		key, val := c.Content[i], c.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		switch key.Value {
		case "image":
			if val.Kind != yaml.ScalarNode {
				continue
			}
			if err := ValidateImageRef(val.Value); err != nil {
				return fmt.Errorf("corpus: manifest line %d: %w", val.Line, err)
			}
		case "imagePullPolicy":
			if val.Kind != yaml.ScalarNode || (val.Value != "IfNotPresent" && val.Value != "Always") {
				return fmt.Errorf("corpus: manifest line %d: imagePullPolicy %q: want IfNotPresent or Always", val.Line, val.Value)
			}
		}
	}
	return nil
}
