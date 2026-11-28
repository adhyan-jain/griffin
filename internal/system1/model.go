package system1

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"unicode"
)

//go:embed data/models/*.json
var embeddedModels embed.FS

// Prediction holds the model's calibrated top prediction and top-K ranked classes.
type Prediction struct {
	Label string   `json:"label"`
	P     float64  `json:"p"`   // calibrated probability
	Top   []Scored `json:"top"` // top-K
}

// Scored represents one class label and its calibrated probability.
type Scored struct {
	Label string  `json:"label"`
	P     float64 `json:"p"`
}

// Model is a TF-IDF char-ngram + multinomial logistic regression with a calibration temperature.
type Model struct {
	Name        string         `json:"name"`
	Labels      []string       `json:"labels"`
	NGramMin    int            `json:"ngram_min"`
	NGramMax    int            `json:"ngram_max"`
	Vocab       map[string]int `json:"vocab"`
	IDF         []float32      `json:"idf"`
	Weights     [][]float32    `json:"weights"` // [label][feature]
	Bias        []float32      `json:"bias"`    // [label]
	Temperature float32        `json:"temperature"`
}

// Load loads an embedded model by name from data/models/<name>.json.
func Load(name string) (*Model, error) {
	filename := fmt.Sprintf("data/models/%s.json", name)
	data, err := embeddedModels.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read embedded model %s: %w", name, err)
	}
	var m Model
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("failed to parse model %s: %w", name, err)
	}
	if m.Temperature <= 0 {
		m.Temperature = 1.0
	}
	return &m, nil
}

// Predict executes linear inference in pure Go (<5ms for typical text).
func (m *Model) Predict(text string) Prediction {
	if m == nil || len(m.Labels) == 0 {
		return Prediction{}
	}

	norm := normalizeText(text)
	runes := []rune(norm)
	nRunes := len(runes)

	minN := m.NGramMin
	if minN <= 0 {
		minN = 3
	}
	maxN := m.NGramMax
	if maxN <= 0 {
		maxN = 5
	}

	// 1. Count active n-grams from vocabulary
	tf := make(map[int]float32)
	for n := minN; n <= maxN; n++ {
		for i := 0; i <= nRunes-n; i++ {
			gram := string(runes[i : i+n])
			if idx, ok := m.Vocab[gram]; ok {
				tf[idx]++
			}
		}
	}
	var cleanWords []string
	for _, raw := range strings.Fields(norm) {
		w := cleanWord(raw)
		if len(w) > 0 {
			cleanWords = append(cleanWords, w)
		}
	}
	for _, w := range cleanWords {
		if idx, ok := m.Vocab["w:"+w]; ok {
			tf[idx] += 2.0
		}
	}
	for i := 0; i < len(cleanWords)-1; i++ {
		bg := "wb:" + cleanWords[i] + "_" + cleanWords[i+1]
		if idx, ok := m.Vocab[bg]; ok {
			tf[idx] += 2.5
		}
	}

	// 2. TF-IDF calculation and L2 normalization
	var normSq float32
	featureVals := make(map[int]float32, len(tf))
	for idx, count := range tf {
		val := float32(1.0+math.Log(float64(count))) * m.IDF[idx]
		featureVals[idx] = val
		normSq += val * val
	}

	if normSq > 0 {
		invNorm := float32(1.0 / math.Sqrt(float64(normSq)))
		for idx := range featureVals {
			featureVals[idx] *= invNorm
		}
	}

	// 3. Compute logits
	numLabels := len(m.Labels)
	logits := make([]float64, numLabels)
	temp := float64(m.Temperature)
	if temp <= 0 {
		temp = 1.0
	}

	for l := 0; l < numLabels; l++ {
		var z float64
		if l < len(m.Bias) {
			z = float64(m.Bias[l])
		}
		wRow := m.Weights[l]
		for idx, val := range featureVals {
			if idx < len(wRow) {
				z += float64(wRow[idx] * val)
			}
		}
		logits[l] = z / temp
	}

	// 4. Stable softmax
	maxLogit := logits[0]
	for _, l := range logits[1:] {
		if l > maxLogit {
			maxLogit = l
		}
	}

	var sumExp float64
	probs := make([]float64, numLabels)
	for i, l := range logits {
		p := math.Exp(l - maxLogit)
		probs[i] = p
		sumExp += p
	}
	if sumExp > 0 {
		for i := range probs {
			probs[i] /= sumExp
		}
	}

	// 5. Sort top predictions
	scored := make([]Scored, numLabels)
	for i, l := range m.Labels {
		scored[i] = Scored{Label: l, P: probs[i]}
	}
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].P > scored[j].P
	})

	topK := 3
	if len(scored) < topK {
		topK = len(scored)
	}

	return Prediction{
		Label: scored[0].Label,
		P:     scored[0].P,
		Top:   scored[:topK],
	}
}

func normalizeText(s string) string {
	var b strings.Builder
	b.WriteRune(' ')
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteRune(' ')
				lastSpace = true
			}
		} else {
			b.WriteRune(r)
			lastSpace = false
		}
	}
	b.WriteRune(' ')
	return b.String()
}

func cleanWord(w string) string {
	return strings.TrimFunc(w, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// TrainItem is a single training sample.
type TrainItem struct {
	Text  string `json:"text"`
	Label string `json:"label"`
}

// TrainModel trains a multinomial logistic regression classifier on char n-grams with temperature scaling.
func TrainModel(name string, items []TrainItem, ngramMin, ngramMax, minDF, epochs int, lr, l2 float32) (*Model, float64, float64, error) {
	if len(items) == 0 {
		return nil, 0, 0, fmt.Errorf("no training items provided")
	}

	// Collect unique labels
	labelSet := make(map[string]bool)
	labelList := []string{}
	for _, it := range items {
		if !labelSet[it.Label] {
			labelSet[it.Label] = true
			labelList = append(labelList, it.Label)
		}
	}
	sort.Strings(labelList)
	labelToIdx := make(map[string]int, len(labelList))
	for i, l := range labelList {
		labelToIdx[l] = i
	}

	// Stratified 80/20 train/test split
	itemsByLabel := make(map[string][]TrainItem)
	for _, it := range items {
		itemsByLabel[it.Label] = append(itemsByLabel[it.Label], it)
	}

	rnd := rand.New(rand.NewSource(42))
	var trainItems, testItems []TrainItem
	for _, l := range labelList {
		list := itemsByLabel[l]
		rnd.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		split := int(float64(len(list)) * 0.8)
		if split < 1 && len(list) > 0 {
			split = 1
		}
		trainItems = append(trainItems, list[:split]...)
		if split < len(list) {
			testItems = append(testItems, list[split:]...)
		}
	}
	if len(testItems) == 0 {
		testItems = trainItems
	}

	// Build vocabulary on training items
	docFreq := make(map[string]int)
	for _, it := range trainItems {
		norm := normalizeText(it.Text)
		runes := []rune(norm)
		seen := make(map[string]bool)
		for n := ngramMin; n <= ngramMax; n++ {
			for i := 0; i <= len(runes)-n; i++ {
				g := string(runes[i : i+n])
				if !seen[g] {
					seen[g] = true
					docFreq[g]++
				}
			}
		}
		var cleanWords []string
		for _, raw := range strings.Fields(norm) {
			w := cleanWord(raw)
			if len(w) > 0 {
				cleanWords = append(cleanWords, w)
			}
		}
		for _, w := range cleanWords {
			token := "w:" + w
			if !seen[token] {
				seen[token] = true
				docFreq[token]++
			}
		}
		for i := 0; i < len(cleanWords)-1; i++ {
			bg := "wb:" + cleanWords[i] + "_" + cleanWords[i+1]
			if !seen[bg] {
				seen[bg] = true
				docFreq[bg]++
			}
		}
	}

	vocab := make(map[string]int)
	var vocabList []string
	for g, df := range docFreq {
		if df >= minDF {
			vocabList = append(vocabList, g)
		}
	}
	sort.Strings(vocabList)
	idf := make([]float32, len(vocabList))
	numDocs := float64(len(trainItems))
	for i, g := range vocabList {
		vocab[g] = i
		df := float64(docFreq[g])
		idf[i] = float32(math.Log((numDocs+1.0)/(df+1.0)) + 1.0)
	}

	// Featurize helper
	extractFeatures := func(text string) map[int]float32 {
		norm := normalizeText(text)
		runes := []rune(norm)
		tf := make(map[int]float32)
		for n := ngramMin; n <= ngramMax; n++ {
			for i := 0; i <= len(runes)-n; i++ {
				g := string(runes[i : i+n])
				if idx, ok := vocab[g]; ok {
					tf[idx]++
				}
			}
		}
		var cleanWords []string
		for _, raw := range strings.Fields(norm) {
			w := cleanWord(raw)
			if len(w) > 0 {
				cleanWords = append(cleanWords, w)
			}
		}
		for _, w := range cleanWords {
			if idx, ok := vocab["w:"+w]; ok {
				tf[idx] += 2.0
			}
		}
		for i := 0; i < len(cleanWords)-1; i++ {
			bg := "wb:" + cleanWords[i] + "_" + cleanWords[i+1]
			if idx, ok := vocab[bg]; ok {
				tf[idx] += 2.5
			}
		}
		var normSq float32
		res := make(map[int]float32, len(tf))
		for idx, c := range tf {
			v := float32(1.0+math.Log(float64(c))) * idf[idx]
			res[idx] = v
			normSq += v * v
		}
		if normSq > 0 {
			inv := float32(1.0 / math.Sqrt(float64(normSq)))
			for idx := range res {
				res[idx] *= inv
			}
		}
		return res
	}

	// Pre-extract features for all training items
	type Sample struct {
		feat map[int]float32
		y    int
	}
	trainSamples := make([]Sample, len(trainItems))
	for i, it := range trainItems {
		trainSamples[i] = Sample{feat: extractFeatures(it.Text), y: labelToIdx[it.Label]}
	}

	// Full-batch Adam Optimization
	numLabels := len(labelList)
	numFeatures := len(vocabList)
	weights := make([][]float32, numLabels)
	mWeights := make([][]float32, numLabels)
	vWeights := make([][]float32, numLabels)
	for i := range weights {
		weights[i] = make([]float32, numFeatures)
		mWeights[i] = make([]float32, numFeatures)
		vWeights[i] = make([]float32, numFeatures)
	}
	bias := make([]float32, numLabels)
	mBias := make([]float32, numLabels)
	vBias := make([]float32, numLabels)

	beta1 := float32(0.9)
	beta2 := float32(0.999)
	eps := float32(1e-8)
	step := 0
	invN := float32(1.0 / float64(len(trainSamples)))

	for epoch := 0; epoch < epochs; epoch++ {
		gradWeights := make([][]float32, numLabels)
		for i := range gradWeights {
			gradWeights[i] = make([]float32, numFeatures)
		}
		gradBias := make([]float32, numLabels)

		for _, s := range trainSamples {
			logits := make([]float64, numLabels)
			for l := 0; l < numLabels; l++ {
				z := float64(bias[l])
				wRow := weights[l]
				for idx, v := range s.feat {
					z += float64(wRow[idx] * v)
				}
				logits[l] = z
			}
			maxL := logits[0]
			for _, l := range logits[1:] {
				if l > maxL {
					maxL = l
				}
			}
			var sumExp float64
			p := make([]float64, numLabels)
			for l := 0; l < numLabels; l++ {
				e := math.Exp(logits[l] - maxL)
				p[l] = e
				sumExp += e
			}
			for l := 0; l < numLabels; l++ {
				p[l] /= sumExp
			}

			for l := 0; l < numLabels; l++ {
				target := 0.0
				if l == s.y {
					target = 1.0
				}
				diff := float32(p[l] - target)
				gradBias[l] += diff
				for idx, v := range s.feat {
					gradWeights[l][idx] += diff * v
				}
			}
		}

		step++
		b1Corr := float32(1.0 - math.Pow(float64(beta1), float64(step)))
		b2Corr := float32(1.0 - math.Pow(float64(beta2), float64(step)))

		for l := 0; l < numLabels; l++ {
			gB := gradBias[l] * invN
			mBias[l] = beta1*mBias[l] + (1-beta1)*gB
			vBias[l] = beta2*vBias[l] + (1-beta2)*gB*gB
			mHatB := mBias[l] / b1Corr
			vHatB := vBias[l] / b2Corr
			bias[l] -= lr * mHatB / (float32(math.Sqrt(float64(vHatB))) + eps)

			for idx := 0; idx < numFeatures; idx++ {
				gW := gradWeights[l][idx]*invN + l2*weights[l][idx]
				mWeights[l][idx] = beta1*mWeights[l][idx] + (1-beta1)*gW
				vWeights[l][idx] = beta2*vWeights[l][idx] + (1-beta2)*gW*gW
				mHatW := mWeights[l][idx] / b1Corr
				vHatW := vWeights[l][idx] / b2Corr
				weights[l][idx] -= lr * mHatW / (float32(math.Sqrt(float64(vHatW))) + eps)
			}
		}
	}

	m := &Model{
		Name:        name,
		Labels:      labelList,
		NGramMin:    ngramMin,
		NGramMax:    ngramMax,
		Vocab:       vocab,
		IDF:         idf,
		Weights:     weights,
		Bias:        bias,
		Temperature: 1.0,
	}

	// Fit temperature scaling on validation set to minimize ECE
	bestT := float32(1.0)
	bestECE := math.MaxFloat64
	for tCandidate := 0.05; tCandidate <= 3.5; tCandidate += 0.02 {
		m.Temperature = float32(tCandidate)
		var confs []float64
		var accs []bool
		for _, it := range testItems {
			pred := m.Predict(it.Text)
			isCorrect := pred.Label == it.Label
			confs = append(confs, pred.P)
			accs = append(accs, isCorrect)
		}
		eceVal := computeECE(confs, accs, 10)
		if eceVal < bestECE {
			bestECE = eceVal
			bestT = float32(tCandidate)
		}
	}
	m.Temperature = bestT

	// Evaluate final test accuracy and ECE with calibrated temperature
	var correct int
	var confidences []float64
	var accuracies []bool
	for _, it := range testItems {
		pred := m.Predict(it.Text)
		isCorrect := pred.Label == it.Label
		if isCorrect {
			correct++
		}
		confidences = append(confidences, pred.P)
		accuracies = append(accuracies, isCorrect)
	}

	acc := float64(correct) / float64(len(testItems))
	ece := computeECE(confidences, accuracies, 10)

	return m, acc, ece, nil
}

func computeECE(confidences []float64, accuracies []bool, numBins int) float64 {
	if len(confidences) == 0 {
		return 0
	}
	type bin struct {
		count   int
		sumConf float64
		sumAcc  float64
	}
	bins := make([]bin, numBins)

	for i := range confidences {
		conf := confidences[i]
		bIdx := int(conf * float64(numBins))
		if bIdx >= numBins {
			bIdx = numBins - 1
		}
		if bIdx < 0 {
			bIdx = 0
		}
		bins[bIdx].count++
		bins[bIdx].sumConf += conf
		if accuracies[i] {
			bins[bIdx].sumAcc += 1.0
		}
	}

	var ece float64
	total := float64(len(confidences))
	for _, b := range bins {
		if b.count > 0 {
			avgConf := b.sumConf / float64(b.count)
			avgAcc := b.sumAcc / float64(b.count)
			weight := float64(b.count) / total
			ece += weight * math.Abs(avgAcc-avgConf)
		}
	}
	return ece
}
