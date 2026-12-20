// The language of an import file (FEAT-018.5, FEAT-018.6). Each language is
// one test here and one entry where the page names it:
//   dmn    a DMN decision table file, which is XML: its name ends in .dmn or
//          .xml, or its text starts with '<';
//   cedar  a Cedar policy set: its name ends in .cedar, or its text starts
//          (after comments and whitespace) with an annotation, permit or forbid;
//   json   anything else: an export file, a policy document or an array.
export type Language = 'json' | 'dmn' | 'cedar';

// startsAsCedar is true when the text begins with a Cedar policy, after any
// leading whitespace and '//' comment lines.
export function startsAsCedar(text: string): boolean {
  const body = text.replace(/^(\s|\/\/[^\n]*)*/, '');
  return /^(@|permit\b|forbid\b)/.test(body);
}

// languageOf detects the language of a file from its name and its text.
export function languageOf(fileName: string, text: string): Language {
  if (/\.cedar$/i.test(fileName)) return 'cedar';
  if (/\.(dmn|xml)$/i.test(fileName) || text.trimStart().startsWith('<')) return 'dmn';
  if (startsAsCedar(text)) return 'cedar';
  return 'json';
}
