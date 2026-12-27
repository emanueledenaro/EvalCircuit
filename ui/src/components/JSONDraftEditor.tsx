import { useEffect, useRef, useState } from 'react';
import { t } from '../i18n';

type JSONDraftEditorProps = {
  label: string;
  value: unknown;
  expectArray?: boolean;
  onCommit: (parsed: unknown) => void;
};

/**
 * Editable JSON textarea that preserves cursor position while typing.
 * External updates only resync the raw text when the editor is not focused.
 */
export function JSONDraftEditor({ label, value, expectArray = false, onCommit }: JSONDraftEditorProps) {
  const [raw, setRaw] = useState(() => JSON.stringify(value, null, 2));
  const [error, setError] = useState('');
  const focusedRef = useRef(false);

  useEffect(() => {
    if (!focusedRef.current) {
      setRaw(JSON.stringify(value, null, 2));
      setError('');
    }
  }, [value]);

  const handleChange = (next: string) => {
    setRaw(next);
    try {
      const parsed: unknown = JSON.parse(next);
      if (expectArray && !Array.isArray(parsed)) {
        throw new Error(t('serve una lista tra parentesi quadre', 'a list in square brackets is needed'));
      }
      setError('');
      onCommit(parsed);
    } catch (err) {
      setError((err as Error).message);
    }
  };

  return (
    <label className="field">
      <span>{label}</span>
      <textarea
        className="code"
        value={raw}
        onFocus={() => {
          focusedRef.current = true;
        }}
        onBlur={() => {
          focusedRef.current = false;
          if (!error) {
            setRaw(JSON.stringify(value, null, 2));
          }
        }}
        onChange={(e) => handleChange(e.target.value)}
      />
      {error && (
        <span className="inline-error">
          {t('JSON non valido', 'Invalid JSON')}: {error}.{' '}
          {t("Resta attiva l'ultima versione corretta.", 'The last valid version is still in use.')}
        </span>
      )}
    </label>
  );
}
