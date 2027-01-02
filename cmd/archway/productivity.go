package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"strings"

	"github.com/example/archway/internal/intelligence"
)

func productivityCmd(args []string) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if len(args) == 1 && args[0] == "list" {
		return enc.Encode(intelligence.Templates())
	}
	if len(args) == 0 || args[0] != "run" {
		return errors.New("use intelligence productivity list or run -template ID -task-file PATH -candidates ROUTES -gateway URL [-image PATH]")
	}
	fs := flag.NewFlagSet("intelligence productivity run", flag.ContinueOnError)
	template := fs.String("template", "", "reviewed template ID")
	file := fs.String("task-file", "", "prompt file")
	image := fs.String("image", "", "local PNG/JPEG image")
	candidates := fs.String("candidates", "", "ordered logical routes")
	gateway := fs.String("gateway", "", "protected loopback gateway")
	cloud := fs.Bool("allow-cloud-generation", false, "cloud eligibility")
	cloudImage := fs.Bool("allow-cloud-image", false, "separate image disclosure eligibility")
	contextBytes := fs.Int("context-bytes", 8192, "text context bytes")
	tokens := fs.Int("answer-tokens", 512, "requested output tokens")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *template == "" || *file == "" || *candidates == "" {
		return errors.New("template, task-file and candidates required")
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("interactive terminal required")
	}
	prompt, err := agentTask(*file)
	if err != nil {
		return err
	}
	var media intelligence.Media
	if *image != "" {
		media, err = intelligence.LoadImage(*image)
		if err != nil {
			return err
		}
	}
	c, err := intelligence.New(*gateway, os.Getenv("ARCHWAY_INTELLIGENCE_GATEWAY_KEY"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	reader := bufio.NewReaderSize(os.Stdin, 256)
	res, err := c.Productivity(ctx, intelligence.Options{Candidates: strings.Split(*candidates, ","), AllowCloud: *cloud, ContextBytes: *contextBytes, AnswerTokens: *tokens}, *template, prompt, media, *cloudImage, func(ctx context.Context, r intelligence.ProductivityReview) (bool, error) {
		return interactiveApproval(ctx, reader, r)
	})
	if e := enc.Encode(res); e != nil {
		return e
	}
	return err
}
