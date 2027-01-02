function holdsInOrder(text: string, word: string): boolean {
  let from = 0;
  for (const letter of word) {
    from = text.indexOf(letter, from) + 1;
    if (from === 0) {
      return false;
    }
  }
  return true;
}

/** Tells whether each word of `query` is in one of `texts`: its letters in order, others between them allowed, letter case ignored. */
export function fuzzyMatch(query: string, texts: readonly string[]): boolean {
  const lowered = texts.map((text) => text.toLowerCase());
  return query
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .every((word) => lowered.some((text) => holdsInOrder(text, word)));
}
