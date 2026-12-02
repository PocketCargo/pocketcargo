package appkit

type Module interface {
	Name() string
	Register(*Builder) error
}
