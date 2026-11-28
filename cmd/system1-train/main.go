package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/griffin/core/internal/system1"
)

func main() {
	dataFile := flag.String("data", "", "Path to input JSONL training data")
	name := flag.String("name", "", "Model name (e.g. router, triage)")
	outputFile := flag.String("output", "", "Path to output JSON model file")
	ngramMin := flag.Int("ngram-min", 3, "Minimum char n-gram length")
	ngramMax := flag.Int("ngram-max", 5, "Maximum char n-gram length")
	minDF := flag.Int("min-df", 2, "Minimum document frequency for n-gram vocabulary")
	epochs := flag.Int("epochs", 40, "Number of SGD training epochs")
	lr := flag.Float64("lr", 0.2, "Learning rate for SGD")
	l2 := flag.Float64("l2", 0.0001, "L2 regularization strength")
	flag.Parse()

	if *dataFile == "" || *name == "" || *outputFile == "" {
		fmt.Fprintf(os.Stderr, "Usage: system1-train --data=<data.jsonl> --name=<model-name> --output=<model.json>\n")
		os.Exit(1)
	}

	f, err := os.Open(*dataFile)
	if err != nil {
		log.Fatalf("failed to open data file: %v", err)
	}
	defer f.Close()

	var items []system1.TrainItem
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		text := scanner.Text()
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		var it system1.TrainItem
		if err := json.Unmarshal([]byte(text), &it); err != nil {
			log.Fatalf("failed to parse JSONL line %d: %v", lineNo, err)
		}
		if it.Text != "" && it.Label != "" {
			items = append(items, it)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Fatalf("scanner error: %v", err)
	}

	fmt.Printf("Loaded %d training samples from %s for model %s\n", len(items), *dataFile, *name)
	m, acc, ece, err := system1.TrainModel(*name, items, *ngramMin, *ngramMax, *minDF, *epochs, float32(*lr), float32(*l2))
	if err != nil {
		log.Fatalf("training failed: %v", err)
	}

	fmt.Printf("Model %s trained successfully:\n", *name)
	fmt.Printf("  Labels: %d (%v)\n", len(m.Labels), m.Labels)
	fmt.Printf("  Vocabulary size: %d\n", len(m.Vocab))
	fmt.Printf("  Temperature: %.2f\n", m.Temperature)
	fmt.Printf("  Validation Accuracy: %.2f%%\n", acc*100.0)
	fmt.Printf("  ECE (calibration error): %.4f\n", ece)

	outBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		log.Fatalf("failed to marshal model: %v", err)
	}

	if err := os.WriteFile(*outputFile, outBytes, 0644); err != nil {
		log.Fatalf("failed to write output model: %v", err)
	}
	fmt.Printf("Saved trained model to %s\n", *outputFile)
}
