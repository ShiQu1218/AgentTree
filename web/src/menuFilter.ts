interface Item { label: string }
interface Group<T extends Item> { items: T[] }

/** The groups whose items contain every word of the query, ignoring case; empty groups are left out. */
export function filterGroups<T extends Item, G extends Group<T>>(groups: G[], query: string): G[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return groups;
  return groups
    .map((group) => ({ ...group, items: group.items.filter((item) => words.every((w) => item.label.toLowerCase().includes(w))) }))
    .filter((group) => group.items.length > 0);
}

/** The query after a key press, or null when the key does not edit it. */
export function nextQuery(query: string, key: { key: string; ctrlKey?: boolean; metaKey?: boolean; altKey?: boolean }): string | null {
  if (key.ctrlKey || key.metaKey || key.altKey) return null;
  if (key.key === "Backspace") return query === "" ? null : query.slice(0, -1);
  // A leading space would only press the focused item, as it always has.
  if (key.key.length !== 1 || (key.key === " " && query === "")) return null;
  return query + key.key;
}
