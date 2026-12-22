// The Raw tab of a policy: the document as JSON or YAML text (FR-2.2).
// The form, the text and the other tabs edit one document. While the text does
// not parse, the document keeps its last valid value, the text is kept as it
// is typed, and saving is off, so no older document is saved by mistake.
import { useEffect } from 'preact/hooks';
import type { Doc } from './api';
import { Field } from './fields';
import { isMapping, parseRaw, printRaw } from './rawformat';
import type { Format, ParseResult } from './rawformat';

/** The first problem with the text: what it is, and where, when the parser knows. */
export type RawProblem = { message: string; at?: { line: number; column: number } };

/** The Raw tab's state, kept by the editor so it survives a change of tab. */
export type RawState = { format: Format; text: string | null; problem: RawProblem | null };

/** freshRaw is the state for a document that was just loaded: the text follows the document. */
export function freshRaw(format: Format = 'json'): RawState {
  return { format, text: null, problem: null };
}

/** readRaw reads a text in a format and says what it found. */
function readRaw(format: Format, text: string): { problem: RawProblem | null; doc?: Doc } {
  const result: ParseResult = parseRaw(format, text);
  if (!result.ok) return { problem: { message: result.message, at: result.at } };
  if (!isMapping(result.value)) return { problem: { message: 'The document must be a set of fields, not a list or a single value' } };
  return { problem: null, doc: result.value as Doc };
}

const FORMATS: { id: Format; label: string }[] = [{ id: 'json', label: 'JSON' }, { id: 'yaml', label: 'YAML' }];

/** RawDocument shows the document as text and reads the text back into the document. */
export function RawDocument(props: { doc: Doc; raw: RawState; onRaw: (raw: RawState) => void; onDoc: (doc: Doc) => void }) {
  const { doc, raw, onRaw, onDoc } = props;
  // Text that parsed is shown again from the document when the tab is opened
  // again, because the form may have changed it in between. Text that does not
  // parse is kept, so nothing typed is lost.
  useEffect(() => {
    if (raw.problem === null && raw.text !== null) onRaw({ ...raw, text: null });
  }, []);

  const edit = (format: Format, text: string) => {
    const { problem, doc: next } = readRaw(format, text);
    onRaw({ format, text, problem });
    if (next) onDoc(next);
  };
  const switchFormat = (format: Format) => {
    if (format === raw.format) return;
    if (raw.problem === null) { onRaw(freshRaw(format)); return; }
    // Unparsed text is read again in the new format, not dropped.
    edit(format, raw.text ?? '');
  };

  const shown = raw.text ?? printRaw(raw.format, doc);
  const problem = raw.problem;
  return (
    <>
      <div class="row" role="group" aria-label="Text format">
        {FORMATS.map(f => (
          <button key={f.id} type="button" aria-pressed={raw.format === f.id} class={raw.format === f.id ? 'primary' : 'quiet'} onClick={() => switchFormat(f.id)}>{f.label}</button>
        ))}
      </div>
      <Field label={`Document (${raw.format === 'yaml' ? 'YAML' : 'JSON'})`} wide>
        {id => (
          <>
            <textarea id={id} class={problem ? 'code invalid' : 'code'} rows={28} value={shown} spellcheck={false} aria-invalid={!!problem}
              aria-describedby={problem ? `${id}-err` : undefined} onInput={e => edit(raw.format, (e.target as HTMLTextAreaElement).value)} />
            {problem && <p class="field-error" id={`${id}-err`}>{`Not valid ${raw.format === 'yaml' ? 'YAML' : 'JSON'} yet${problem.at ? ` (line ${problem.at.line}, column ${problem.at.column})` : ''}: ${problem.message}. The form shows the last valid document, and saving is off until this parses.`}</p>}
          </>
        )}
      </Field>
    </>
  );
}
