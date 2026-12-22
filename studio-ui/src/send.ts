// The send part of an evaluator leaf (FEAT-027): the input fields the
// evaluator is sent, as the text the author types. Pure, so the form and its
// unit test share it.

// sendText is the field list of a send part as the text of its input.
export function sendText(v: unknown): string {
  return Array.isArray(v) ? v.filter(x => typeof x === 'string').join(', ') : '';
}

// parseSend reads the text of the input as the field names of a send part:
// separated by commas, trimmed, empty entries dropped.
export function parseSend(text: string): string[] {
  return text.split(',').map(x => x.trim()).filter(Boolean);
}
