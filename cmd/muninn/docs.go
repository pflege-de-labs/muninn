package main

import (
	"fmt"
	"github.com/alecthomas/kong"

	mangokong "github.com/alecthomas/mango-kong"
	"github.com/miekg/king"
	"github.com/muesli/roff"
)

type ManCmd struct{}

func (ManCmd) Run(r *rt) error {
	_, err := fmt.Fprint(r.out, mangokong.NewManPage(1, r.app.Model).Build(roff.NewDocument()))
	return err
}

type CompletionCmd struct {
	Shell string `arg:"" enum:"bash,zsh,fish" help:"bash, zsh or fish."`
}

type completer interface {
	Completion(*kong.Node, string)
	Out() []byte
}

func (c CompletionCmd) Run(r *rt) error {
	var comp completer
	switch c.Shell {
	case "bash":
		comp = &king.Bash{}
	case "zsh":
		comp = &king.Zsh{}
	default:
		comp = &king.Fish{}
	}
	comp.Completion(r.app.Model.Node, "muninn")
	_, err := r.out.Write(comp.Out())
	return err
}
