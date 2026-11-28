package system1

import "fmt"

// RouterThreshold is the minimum calibrated confidence required for confident routing.
const RouterThreshold = 0.85

// Route holds the predicted domain and confidence.
type Route struct {
	Domain    string  `json:"domain"`
	P         float64 `json:"p"`
	Confident bool    `json:"confident"`
}

// Router wraps a trained system-1 linear text model for domain routing.
type Router struct {
	model *Model
}

// NewRouter loads the embedded router model.
func NewRouter() (*Router, error) {
	m, err := Load("router")
	if err != nil {
		return nil, fmt.Errorf("failed to load router model: %w", err)
	}
	return &Router{model: m}, nil
}

// NewRouterWithModel creates a Router with a specific model.
func NewRouterWithModel(m *Model) *Router {
	return &Router{model: m}
}

// Route classifies a user message into a domain.
func (r *Router) Route(message string) Route {
	if r == nil || r.model == nil {
		return Route{}
	}
	pred := r.model.Predict(message)
	return Route{
		Domain:    pred.Label,
		P:         pred.P,
		Confident: pred.P >= RouterThreshold,
	}
}
