import { useId, useState } from 'react';
import { t } from '../i18n';
import { Suite } from '../types';

type Props = { suite: Suite; onUpdate: (patch: Partial<Suite>) => void };

type NumberProps = {
  label: string;
  hint: string;
  value: number | undefined;
  min: number;
  max?: number;
  whole?: boolean;
  required?: boolean;
  placeholder?: string;
  onChange: (value: number | undefined) => void;
};

function NumberField({ label, hint, value, onChange, ...input }: NumberProps) {
  const [text, setText] = useState(value === undefined ? '' : String(value));
  const id = useId();
  const { min, max, whole, required, placeholder } = input;
  const problem = (raw: string) => {
    if (raw.trim() === '') return required;
    const n = Number(raw);
    return !Number.isFinite(n) || n < min || (max !== undefined && n > max) || (whole && !Number.isInteger(n));
  };
  const range =
    max === undefined
      ? t(`Scrivi un numero da ${min} in su.`, `Enter a number, ${min} or more.`)
      : whole
        ? t(`Scrivi un numero intero da ${min} a ${max}.`, `Enter a whole number from ${min} to ${max}.`)
        : t(`Scrivi un numero da ${min} a ${max}.`, `Enter a number from ${min} to ${max}.`);
  const wrong = problem(text);
  return (
    <label className="field">
      {label}
      <input
        inputMode="decimal"
        value={text}
        placeholder={placeholder}
        aria-invalid={wrong}
        aria-describedby={id}
        onChange={(e) => {
          // Italian keyboards write decimals with a comma.
          const raw = e.target.value.replace(',', '.');
          setText(raw);
          if (!problem(raw)) onChange(raw.trim() === '' ? undefined : Number(raw));
        }}
      />
      <small id={id} className={wrong ? 'fail' : undefined}>
        {wrong
          ? `${range} ${value === undefined ? '' : t(`Per ora resta ${value}.`, `Keeping ${value} for now.`)}`
          : hint}
      </small>
    </label>
  );
}

export function LimitsStep({ suite, onUpdate }: Props) {
  return (
    <>
      <div className="top">
        <div>
          <h1>{t('Requisiti', 'Requirements')}</h1>
          <p className="lead">
            {t(
              'Se anche uno solo non è rispettato, il rilascio viene bloccato.',
              'If even one is not met, the release is blocked.',
            )}
          </p>
        </div>
      </div>
      <section className="panel">
        <h2>{t('Qualità', 'Quality')}</h2>
        <div className="grid">
          <NumberField
            label={t('Risposte corrette, minimo (%)', 'Right answers, minimum (%)')}
            required
            hint={t('Sotto questo valore la variante non passa.', 'Below this value the variant fails.')}
            min={0}
            max={100}
            value={suite.accuracy_floor}
            onChange={(v) => onUpdate({ accuracy_floor: v ?? 0 })}
          />
          <NumberField
            label={t('Calo massimo (punti percentuali)', 'Largest drop (percentage points)')}
            required
            hint={t(
              'Rispetto al report approvato. Con 0 non può peggiorare.',
              'From the approved report. With 0 it cannot get worse.',
            )}
            min={0}
            max={100}
            value={suite.max_regression_pp}
            onChange={(v) => onUpdate({ max_regression_pp: v ?? 0 })}
          />
        </div>
      </section>
      <section className="panel">
        <h2>{t('Tempo e costo', 'Time and cost')}</h2>
        <div className="grid">
          <NumberField
            label={t('Tempo massimo (ms)', 'Maximum time (ms)')}
            hint={t(
              'Il 95% delle risposte deve arrivare entro questo tempo.',
              '95% of answers must arrive within this time.',
            )}
            min={0}
            placeholder={t('Nessun limite', 'No limit')}
            value={suite.max_p95_ms || undefined}
            onChange={(v) => onUpdate({ max_p95_ms: v ?? 0 })}
          />
          <NumberField
            label={t('Costo massimo (USD)', 'Maximum cost (USD)')}
            hint={t('Per ogni risposta corretta.', 'For each right answer.')}
            min={0}
            placeholder={t('Nessun limite', 'No limit')}
            value={suite.max_cost_per_correct_usd}
            onChange={(v) => onUpdate({ max_cost_per_correct_usd: v })}
          />
        </div>
      </section>
      <section className="panel">
        <h2>{t('Come viene eseguito il test', 'How the test runs')}</h2>
        <div className="grid three">
          <NumberField
            label={t('Ripetizioni per caso', 'Repeats per case')}
            required
            whole
            hint={t('Da 1 a 20. Con risposte registrate basta 1.', 'From 1 to 20. With recorded answers 1 is enough.')}
            min={1}
            max={20}
            value={suite.repeats}
            onChange={(v) => onUpdate({ repeats: v ?? 1 })}
          />
          <NumberField
            label={t('Prove in parallelo', 'Trials at the same time')}
            required
            whole
            hint={t('Da 1 a 32.', 'From 1 to 32.')}
            min={1}
            max={32}
            value={suite.workers}
            onChange={(v) => onUpdate({ workers: v ?? 1 })}
          />
          <NumberField
            label={t('Attesa massima (secondi)', 'Longest wait (seconds)')}
            required
            whole
            hint={t('Da 1 a 600, per ogni richiesta.', 'From 1 to 600, for each request.')}
            min={1}
            max={600}
            value={suite.timeout_seconds}
            onChange={(v) => onUpdate({ timeout_seconds: v ?? 30 })}
          />
        </div>
      </section>
      <p className="muted">
        {t(
          'Se dopo aver approvato un report rendi più facile un requisito, EvalCircuit rifiuta il confronto con quel report.',
          'If you make a requirement easier after approving a report, EvalCircuit refuses to compare with that report.',
        )}
      </p>
    </>
  );
}
