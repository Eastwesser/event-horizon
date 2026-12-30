import { describe, expect, it } from 'vitest';
import { groupAuthorsByEmail } from './adminInventoryStatsMerge';

describe('groupAuthorsByEmail', () => {
  it('merges counts for the same email', () => {
    const groups = groupAuthorsByEmail(
      { 'id-a': 100, 'id-b': 8 },
      { 'id-a': 'writer@eh.io', 'id-b': 'writer@eh.io' },
    );
    expect(groups).toHaveLength(1);
    expect(groups[0]?.count).toBe(108);
    expect(groups[0]?.authorIds).toEqual(['id-a', 'id-b']);
  });
});