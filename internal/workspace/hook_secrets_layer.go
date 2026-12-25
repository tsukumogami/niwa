package workspace

import "errors"

// The kinds of place an optional secret can have a source in, as the reason of a
// kept path names them. A reason names the kind and never the path of a file.
const (
	LayerWorkspace = "the workspace config"
	LayerOverlay   = "the workspace overlay"
	LayerPersonal  = "the personal config"
	LayerMachine   = "niwa's own config"
	LayerEnvFile   = "an env file"
	LayerInstance  = "a file niwa wrote in the instance"
)

// layerOfLabel is the kind for each label a layer's vault bundle carries.
var layerOfLabel = map[string]string{baseLayer: LayerWorkspace, overlayLayer: LayerOverlay, personalLayer: LayerPersonal}

// layerError is an error about one layer.
type layerError struct {
	error
	layer string
}

func (e layerError) Unwrap() error { return e.error }

// InLayer is err marked as being about layer, unless it already is about one.
func InLayer(layer string, err error) error {
	if err == nil || layerOf(err) != "" {
		return err
	}
	return layerError{err, layer}
}

// layerOf is the layer err is about, or "".
func layerOf(err error) string {
	var le layerError
	if errors.As(err, &le) {
		return le.layer
	}
	return ""
}
