package eval

import (
	"fmt"
	"sort"
	"strings"
)

// Cases listed in a summary. A pull request is not the place for hundreds of them.
const maxSummaryCases = 20

// SummaryLanguages are the languages a summary can be written in.
var SummaryLanguages = []string{"en", "it"}

// Summary writes a report as Markdown for a pull request. It names cases and
// failed checks, never questions or answers: those can hold personal data.
func Summary(rep Report, lang string) string {
	t := translator(lang)
	var b strings.Builder
	worse, better := 0, 0
	for _, d := range rep.Diff {
		worse += len(d.Regressions)
		better += len(d.Improvements)
	}
	fmt.Fprintf(&b, "### EvalCircuit: %s\n\n", headline(rep, worse, t))
	fmt.Fprintf(&b, "%s %s, %s %s.\n\n", t("Test", "Test"), code(rep.Suite), t("group", "gruppo"), code(rep.Split))

	b.WriteString(t("| Variant | Right answers | Worse | Better | Outcome |\n", "| Variante | Risposte corrette | Peggiorati | Migliorati | Esito |\n"))
	b.WriteString("|---|---:|---:|---:|---|\n")
	for _, s := range rep.Stats {
		w, i := "-", "-"
		for _, d := range rep.Diff {
			if d.Variant == s.Variant {
				w, i = fmt.Sprint(len(d.Regressions)), fmt.Sprint(len(d.Improvements))
			}
		}
		outcome := t("Passes", "Passa")
		if !s.Passed {
			outcome = t("**Blocked**", "**Bloccata**")
		}
		fmt.Fprintf(&b, "| %s | %.1f%% (%d/%d) | %s | %s | %s |\n", code(s.Variant), s.Accuracy, s.Correct, s.Total, w, i, outcome)
	}

	for _, s := range rep.Stats {
		if s.Passed || len(s.Reasons) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s %s:\n", t("Why", "Perché"), code(s.Variant))
		for _, r := range s.Reasons {
			fmt.Fprintf(&b, "- %s\n", plainReason(r, t))
		}
	}
	if worse > 0 {
		fmt.Fprintf(&b, "\n**%s**\n", t("Right before, wrong now", "Prima giusti, adesso sbagliati"))
		listCases(&b, rep, func(d VariantDiff) []CaseDiffEntry { return d.Regressions }, t)
	} else if wrong := wrongCases(rep); len(wrong) > 0 && !rep.GatePassed {
		fmt.Fprintf(&b, "\n**%s**\n", t("Wrong answers", "Risposte sbagliate"))
		writeCases(&b, rep, wrong, t)
	}
	if better > 0 {
		fmt.Fprintf(&b, "\n%s: %d.\n", t("Cases that got better", "Casi migliorati"), better)
	}
	return b.String()
}

// SummaryOfError explains in a pull request why there is no result.
func SummaryOfError(err error, lang string) string {
	t := translator(lang)
	var b strings.Builder
	fmt.Fprintf(&b, "### EvalCircuit: %s\n\n", t("the test did not run", "il test non è partito"))
	if strings.Contains(err.Error(), "baseline incompatible") {
		b.WriteString(t(
			"The test has changed since the approved report: cases, checks, repeats or requirements are different. Run it again, check the result and replace the approved report in this same pull request.\n\n",
			"Il test è cambiato rispetto al report approvato: casi, controlli, ripetizioni o requisiti sono diversi. Eseguilo di nuovo, controlla il risultato e sostituisci il report approvato in questa stessa pull request.\n\n"))
	}
	fmt.Fprintf(&b, "%s\n", code(err.Error()))
	return b.String()
}

func translator(lang string) func(en, it string) string {
	return func(en, it string) string {
		if lang == "it" {
			return it
		}
		return en
	}
}

func headline(rep Report, worse int, t func(en, it string) string) string {
	if rep.GatePassed {
		if worse > 0 {
			return t("passes, but some cases got worse", "passa, ma alcuni casi sono peggiorati")
		}
		return t("passes", "passa")
	}
	if rep.FailureKind != ErrorKindNone && rep.FailureKind != ErrorKindQuality {
		return t("run it again, something failed while running", "da ripetere, qualcosa non ha funzionato durante il test")
	}
	return t("blocked", "bloccato")
}

func plainReason(reason string, t func(en, it string) string) string {
	switch reason {
	case "errori o verdetti sconosciuti":
		return t("Some trials failed or got no verdict.", "Alcune prove hanno dato errore o nessun verdetto.")
	case "accuratezza sotto soglia":
		return t("Too few right answers.", "Troppo poche risposte corrette.")
	case "casi critici falliti":
		return t("Wrong on a critical case.", "Sbaglia un caso critico.")
	case "latenza sopra soglia":
		return t("Slower than the time limit.", "Più lenta del tempo massimo.")
	case "costo per corretto ignoto o sopra soglia":
		return t("The cost is unknown or above the limit.", "Il costo è sconosciuto o sopra il massimo.")
	case "baseline provider o campione differente":
		return t("The approved report has a different number or kind of trials.", "Il report approvato ha un numero o un tipo diverso di prove.")
	case "regressione rispetto alla baseline":
		return t("The score dropped more than allowed.", "Il punteggio è calato più del consentito.")
	case ReasonCaseGotWorse:
		return t("A case that was right is now wrong.", "Un caso prima giusto adesso è sbagliato.")
	case "variante assente nella baseline":
		return t("It is missing from the approved report.", "Non è presente nel report approvato.")
	}
	return code(reason)
}

func wrongCases(rep Report) []CaseDiffEntry {
	seen := map[string]bool{}
	var out []CaseDiffEntry
	blocked := map[string]bool{}
	for _, s := range rep.Stats {
		blocked[s.Variant] = !s.Passed
	}
	for _, x := range rep.Trials {
		key := x.Variant + "\x00" + x.Case
		if x.Passed || !blocked[x.Variant] || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, CaseDiffEntry{Variant: x.Variant, Case: x.Case, Critical: x.Critical})
	}
	return out
}

func listCases(b *strings.Builder, rep Report, pick func(VariantDiff) []CaseDiffEntry, t func(en, it string) string) {
	var all []CaseDiffEntry
	for _, d := range rep.Diff {
		for _, e := range pick(d) {
			e.Variant = d.Variant
			all = append(all, e)
		}
	}
	writeCases(b, rep, all, t)
}

func writeCases(b *strings.Builder, rep Report, cases []CaseDiffEntry, t func(en, it string) string) {
	sort.SliceStable(cases, func(i, j int) bool { return cases[i].Critical && !cases[j].Critical })
	for i, e := range cases {
		if i == maxSummaryCases {
			fmt.Fprintf(b, "- %s\n", fmt.Sprintf(t("%d more in the report.", "Altri %d nel report."), len(cases)-i))
			return
		}
		fmt.Fprintf(b, "- %s, %s", code(e.Case), code(e.Variant))
		if e.Critical {
			b.WriteString(t(", **critical**", ", **critico**"))
		}
		if checks := failedChecks(rep, e); len(checks) > 0 {
			fmt.Fprintf(b, ": %s", strings.Join(checks, ", "))
		}
		b.WriteString("\n")
	}
}

// failedChecks names the checks that said no, and the kind of error when there was no answer.
func failedChecks(rep Report, e CaseDiffEntry) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range rep.Trials {
		if x.Variant != e.Variant || x.Case != e.Case || x.Passed {
			continue
		}
		if x.ErrorKind != ErrorKindNone && !seen[string(x.ErrorKind)] {
			seen[string(x.ErrorKind)] = true
			out = append(out, code(string(x.ErrorKind)))
		}
		for _, g := range x.Grades {
			if g.Verdict != "correct" && !seen[g.ID] {
				seen[g.ID] = true
				out = append(out, code(g.ID))
			}
		}
	}
	return out
}

// code shows text from a file exactly as text. A pull request can come from
// anyone, so a name must not become a link, a mention or a table cell.
func code(text string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case r == '|':
			return '/'
		case r < ' ' || r == 0x7f || r == 0x2028 || r == 0x2029:
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "?"))
	if r := []rune(clean); len(r) > 300 {
		clean = string(r[:300]) + "..."
	}
	if clean = strings.TrimSpace(clean); clean == "" {
		clean = "-"
	}
	return "`" + clean + "`"
}
