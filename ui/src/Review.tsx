import { useEffect, useState } from 'react';
import { t } from './i18n';
import { clock, readDraft, REVIEW_DRAFT, writeDraft } from './browser';
import { Report } from './types';
import {
  buildLabels,
  gradersIn,
  HumanVerdict,
  isReviewFile,
  LabelExport,
  parseReviewFile,
  ReviewFile,
} from './reviews';
import { plural } from './results';
import { downloadJSON, Empty, FileButton, Icon, Message, Pick } from './ui';

type Props = { active: boolean; onDirty: (dirty: boolean) => void };

export function Review({ active, onDirty }: Props) {
  // Verdicts are kept in this browser as they are given, so a closed page loses none.
  const [draft] = useState(() => readDraft<ReviewFile>(REVIEW_DRAFT, isReviewFile));
  const [data, setData] = useState<ReviewFile | null>(draft?.data ?? null);
  const [savedAt, setSavedAt] = useState<number | null>(draft?.at ?? null);
  const [index, setIndex] = useState(() => Math.max(0, draft?.data.casi.findIndex((c) => !c.verdetto_umano) ?? 0));
  const [error, setError] = useState('');
  const [dirty, setDirty] = useState(draft?.unsaved ?? false);
  const [saved, setSaved] = useState(false);
  // The last screen, shown once every case has a verdict.
  const [atEnd, setAtEnd] = useState(false);
  // Verdicts replaced by another file before they were saved to one.
  const [replaced, setReplaced] = useState<{ data: ReviewFile; index: number; atEnd: boolean } | null>(null);

  // Leaving the page is a risk only when the browser could not keep a copy.
  useEffect(() => onDirty(dirty && savedAt === null), [dirty, savedAt, onDirty]);
  useEffect(() => {
    if (data) setSavedAt(writeDraft(REVIEW_DRAFT, data, dirty));
  }, [data, dirty]);

  const cases = data?.casi || [];
  const current = cases[index];
  const done = cases.filter((c) => c.verdetto_umano).length;

  const update = (patch: { verdetto_umano?: HumanVerdict; note_umane?: string }) => {
    if (!data) return;
    setData({ ...data, casi: cases.map((c, i) => (i === index ? { ...c, ...patch } : c)) });
    setDirty(true);
    setSaved(false);
  };
  const move = (to: number) => setIndex(Math.max(0, Math.min(cases.length - 1, to)));
  /** The next case without a verdict, wrapping around. -1 when everything is done. */
  const nextOpen = () => {
    for (let step = 1; step <= cases.length; step++) {
      const i = (index + step) % cases.length;
      if (!cases[i].verdetto_umano) return i;
    }
    return -1;
  };

  useEffect(() => {
    if (!active || !data || atEnd) return;
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (e.ctrlKey || e.metaKey || e.altKey || el.closest('input, textarea, .pick')) return;
      if (e.key === '1') update({ verdetto_umano: 'correct' });
      else if (e.key === '2') update({ verdetto_umano: 'incorrect' });
      else if (e.key === 'ArrowRight') move(index + 1);
      else if (e.key === 'ArrowLeft') move(index - 1);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const open = async (file: File) => {
    try {
      const next = parseReviewFile(await file.text());
      setReplaced(dirty && data ? { data, index, atEnd } : null);
      setData(next);
      const first = next.casi.findIndex((c) => !c.verdetto_umano);
      setIndex(first < 0 ? 0 : first);
      setAtEnd(first < 0);
      setDirty(false);
      setSaved(false);
      setError('');
    } catch {
      setError(
        t(
          `"${file.name}" non è un file di revisione. Scegli quello che finisce con "revisione-umana.json".`,
          `"${file.name}" is not a review file. Choose the one ending in "revisione-umana.json".`,
        ),
      );
    }
  };

  const save = () => {
    downloadJSON(`${data?.dataset || 'casi'}-revisione-umana.json`, data);
    setDirty(false);
    setSaved(true);
  };

  const undo = replaced && (
    <Message
      kind="warning"
      role="status"
      onClose={() => setReplaced(null)}
      action={
        <button
          onClick={() => {
            setData(replaced.data);
            setIndex(replaced.index);
            setAtEnd(replaced.atEnd);
            setDirty(true);
            setSaved(false);
            setReplaced(null);
          }}
        >
          {t('Annulla', 'Undo')}
        </button>
      }
    >
      <p>
        {t(
          'Hai aperto un altro file. I voti di prima non erano salvati: con Annulla li ritrovi.',
          'You opened another file. The earlier verdicts were not saved: Undo brings them back.',
        )}
      </p>
    </Message>
  );

  if (!data || !current) {
    return (
      <>
        <div className="top">
          <div>
            <h1>{t('Revisione umana', 'Human review')}</h1>
            <p className="lead">
              {t(
                'Decidi tu se ogni risposta è giusta. Serve a scoprire quanto sbaglia un giudice AI.',
                'You decide whether each answer is right. It shows how often an AI judge is wrong.',
              )}
            </p>
          </div>
        </div>
        <Empty
          title={t('Apri i casi da valutare', 'Open the cases to review')}
          actions={<FileButton primary label={t('Apri file di revisione', 'Open review file')} onFile={open} />}
        >
          {t(
            'Vedrai una domanda, i documenti e una risposta alla volta. Il nome del file finisce con revisione-umana.json e resta sul tuo computer.',
            'You will see one question, its documents and one answer at a time. The file name ends in revisione-umana.json and stays on your computer.',
          )}
        </Empty>
        {error && (
          <p role="alert" className="fail">
            {error}
          </p>
        )}
      </>
    );
  }

  const complete = done === cases.length;
  const progress = (
    <div
      className="progress"
      role="progressbar"
      aria-label={t('Casi valutati', 'Cases reviewed')}
      aria-valuemin={0}
      aria-valuemax={cases.length}
      aria-valuenow={done}
    >
      <i style={{ width: `${(100 * done) / cases.length}%` }} />
    </div>
  );
  const counter = t(`${done} di ${cases.length} valutati`, `${done} of ${cases.length} reviewed`);

  if (complete && atEnd) {
    return (
      <>
        {undo}
        <div className="top">
          <div>
            <h1>{t('Revisione umana', 'Human review')}</h1>
            <p className="lead">{counter}</p>
          </div>
          <div className="actions">
            <FileButton label={t('Apri altro file', 'Open another file')} onFile={open} />
            <button onClick={() => setAtEnd(false)}>{t('Rivedi i voti', 'Check your verdicts')}</button>
          </div>
        </div>
        {error && (
          <p role="alert" className="fail">
            {error}
          </p>
        )}
        {progress}
        <section className="panel row finish">
          <div role="status">
            <h2>{t(`Hai valutato tutti i ${cases.length} casi`, `You reviewed all ${cases.length} cases`)}</h2>
            {dirty ? (
              <p className="muted">
                {t(
                  'I voti sono solo in questo browser. Salvali in un file per usarli.',
                  'Your verdicts are only in this browser. Save them to a file to use them.',
                )}
              </p>
            ) : (
              <p className="pass">
                {saved
                  ? t('Voti salvati sul tuo computer.', 'Verdicts saved on your computer.')
                  : t('I voti sono già nel file che hai aperto.', 'The verdicts are already in the file you opened.')}
              </p>
            )}
          </div>
          {dirty && (
            <button className="primary" onClick={save}>
              <Icon name="down" />
              {t('Salva voti', 'Save verdicts')}
            </button>
          )}
        </section>
        <Export data={data} done={done} />
      </>
    );
  }

  const following = nextOpen();
  return (
    <>
      {undo}
      <div className="top">
        <div>
          <h1>{t('Revisione umana', 'Human review')}</h1>
          <p className="lead">
            <span aria-live="polite">{counter}</span>
            {dirty &&
              savedAt &&
              t(`. Copia in questo browser delle ${clock(savedAt)}`, `. Copy in this browser from ${clock(savedAt)}`)}
          </p>
        </div>
        <div className="actions">
          <FileButton label={t('Apri altro file', 'Open another file')} onFile={open} />
          <button onClick={save}>
            <Icon name="down" />
            <span aria-live="polite">{saved ? t('Voti salvati', 'Saved') : t('Salva voti', 'Save verdicts')}</span>
            {dirty && <span className="dot" />}
          </button>
        </div>
      </div>
      {error && (
        <p role="alert" className="fail">
          {error}
        </p>
      )}

      {progress}

      <section className="panel judge">
        <div>
          <p className="muted">{t('Domanda', 'Question')}</p>
          <h2>{current.domanda}</h2>
          <p className="muted">{t('Risposta da valutare', 'Answer to review')}</p>
          <p className="answer">{current.risposta}</p>
        </div>
        <div>
          <p className="muted">{t('Cosa dicono i documenti', 'What the documents say')}</p>
          {current.documenti.map((d, i) => (
            <p key={i}>{d}</p>
          ))}
        </div>
      </section>

      <section>
        <div className="head">
          <h2 id="ask">
            {t(
              'La risposta è giusta, guardando solo i documenti?',
              'Is the answer right, looking only at the documents?',
            )}
          </h2>
        </div>
        <div className="vote" role="group" aria-labelledby="ask">
          <button
            className="yes"
            aria-pressed={current.verdetto_umano === 'correct'}
            onClick={() => update({ verdetto_umano: 'correct' })}
          >
            {t('Giusta', 'Right')} <kbd>1</kbd>
          </button>
          <button
            className="no"
            aria-pressed={current.verdetto_umano === 'incorrect'}
            onClick={() => update({ verdetto_umano: 'incorrect' })}
          >
            {t('Sbagliata', 'Wrong')} <kbd>2</kbd>
          </button>
        </div>
        {current.verdetto_umano && current.verdetto_proposto && (
          <p className="proposal" role="status">
            <strong>
              {current.verdetto_proposto === current.verdetto_umano
                ? t("Anche Claude l'ha giudicata", 'Claude agrees: it is')
                : t("Claude invece l'ha giudicata", 'Claude disagrees: it called it')}{' '}
              {current.verdetto_proposto === 'correct' ? t('giusta', 'right') : t('sbagliata', 'wrong')}.
            </strong>{' '}
            {current.motivazione}
            {current.caso_limite &&
              ` ${t('È un caso dubbio: due persone potrebbero non essere d’accordo.', 'This one is debatable: two people could disagree.')}`}
          </p>
        )}
        <div className="pager">
          <button disabled={index === 0} onClick={() => move(index - 1)}>
            {t('Precedente', 'Previous')}
          </button>
          <Pick
            inline
            label={t('Caso', 'Case')}
            value={String(index)}
            options={cases.map((c, i) => ({
              value: String(i),
              label: t(`${i + 1} di ${cases.length}`, `${i + 1} of ${cases.length}`),
              hint: c.verdetto_umano ? t('Valutato', 'Reviewed') : undefined,
            }))}
            onChange={(value) => move(Number(value))}
          />
          {following >= 0 ? (
            <button className="primary" disabled={!current.verdetto_umano} onClick={() => move(following)}>
              {t('Prossimo caso', 'Next case')}
            </button>
          ) : (
            <button className="primary" onClick={() => setAtEnd(true)}>
              {t('Concludi', 'Finish')}
            </button>
          )}
        </div>
        <label className="field">
          {t('Nota facoltativa', 'Optional note')}
          <textarea
            rows={2}
            value={current.note_umane || ''}
            onChange={(e) => update({ note_umane: e.target.value })}
          />
        </label>
      </section>

      <Export data={data} done={done} />
    </>
  );
}

function Export({ data, done }: { data: ReviewFile; done: number }) {
  const [report, setReport] = useState<Report | null>(null);
  const [grader, setGrader] = useState('');
  const [result, setResult] = useState<LabelExport | null>(null);
  const [error, setError] = useState('');
  const graders = report ? gradersIn(report) : [];
  const ready = result ? Object.keys(result.labels).length : 0;

  useEffect(() => {
    let live = true;
    setResult(null);
    if (report && grader) {
      buildLabels(data.casi, report, grader)
        .then((r) => live && setResult(r))
        .catch(
          () =>
            live &&
            setError(
              t(
                'Questo browser non può controllare le risposte. Apri il pannello da 127.0.0.1 o in HTTPS.',
                'This browser cannot check the answers. Open the panel from 127.0.0.1 or over HTTPS.',
              ),
            ),
        );
    }
    return () => {
      live = false;
    };
  }, [data, report, grader]);

  const open = async (file: File) => {
    setError('');
    try {
      const next = JSON.parse(await file.text()) as Report;
      const names = gradersIn(next);
      if (names.length === 0) throw new Error('no graders');
      setReport(next);
      setGrader(names.length === 1 ? names[0] : '');
    } catch {
      setReport(null);
      setGrader('');
      setError(
        t(
          `"${file.name}" non è un report con i verdetti di un giudice.`,
          `"${file.name}" is not a report with the verdicts of a judge.`,
        ),
      );
    }
  };

  return (
    <section className="panel">
      <h2>{t('Confronta i tuoi voti con il giudice AI', 'Compare your verdicts with the AI judge')}</h2>
      <p className="muted">
        {t(
          'Apri il report creato con il giudice AI. EvalCircuit prepara il file per il comando calibrate e include solo le risposte identiche a quelle che hai letto.',
          'Open the report created with the AI judge. EvalCircuit prepares the file for the calibrate command and includes only the answers identical to those you read.',
        )}
      </p>
      <div className="actions">
        <FileButton
          label={report ? t('Cambia report', 'Change report') : t('Apri report del giudice', 'Open the judge report')}
          onFile={open}
        />
        {graders.length > 1 && (
          <Pick
            inline
            label={t('Giudice', 'Judge')}
            value={grader}
            options={[{ value: '', label: t('Scegli', 'Choose') }, ...graders.map((g) => ({ value: g, label: g }))]}
            onChange={setGrader}
          />
        )}
      </div>
      {error && (
        <p role="alert" className="fail">
          {error}
        </p>
      )}
      {result && (
        <>
          <p role="status">
            <strong>
              {t(plural(ready, 'voto pronto', 'voti pronti'), plural(ready, 'verdict ready', 'verdicts ready'))}.
            </strong>
            {result.unreviewed > 0 &&
              ` ${t(
                `${plural(result.unreviewed, 'risposta', 'risposte')} senza il tuo voto.`,
                `${plural(result.unreviewed, 'answer', 'answers')} without your verdict.`,
              )}`}
            {result.changed > 0 &&
              ` ${t(
                `Non incluse perché diverse da quelle che hai letto: ${result.changed}.`,
                `Left out because they differ from the ones you read: ${result.changed}.`,
              )}`}
            {done === 0 && ` ${t('Vota almeno un caso.', 'Review at least one case.')}`}
          </p>
          <button disabled={ready === 0} onClick={() => downloadJSON('reviews.json', result.labels)}>
            <Icon name="down" />
            {t('Scarica voti per calibrate', 'Download verdicts for calibrate')}
          </button>
        </>
      )}
    </section>
  );
}
