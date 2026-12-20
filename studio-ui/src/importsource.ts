// The language of an import file (FEAT-018.6). A DMN decision table file is
// XML: it is DMN when its name ends in .dmn or .xml, or when its text starts
// with '<'. Anything else is the JSON that the import takes. A second
// language is one more test here and one more entry where the page names it.
export function isDMN(fileName: string, text: string): boolean {
  return /\.(dmn|xml)$/i.test(fileName) || text.trimStart().startsWith('<');
}
