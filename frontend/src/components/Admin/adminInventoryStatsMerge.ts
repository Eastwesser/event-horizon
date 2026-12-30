export type AuthorGroup = {
  label: string;
  count: number;
  authorIds: string[];
};

/** Collapse multiple author_id rows that share the same account email. */
export function groupAuthorsByEmail(
  byAuthor: Record<string, number>,
  authorEmails: Record<string, string>,
): AuthorGroup[] {
  const acc = new Map<string, AuthorGroup>();
  for (const [authorId, count] of Object.entries(byAuthor)) {
    const label = authorEmails[authorId]?.trim() || authorId;
    const cur = acc.get(label);
    if (cur) {
      cur.count += count;
      cur.authorIds.push(authorId);
    } else {
      acc.set(label, { label, count, authorIds: [authorId] });
    }
  }
  return [...acc.values()].toSorted((a, b) => {
    if (b.count !== a.count) return b.count - a.count;
    return a.label.localeCompare(b.label);
  });
}