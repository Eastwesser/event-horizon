import { useEffect, useState } from 'react';
import { getNickname, subscribeNickname } from '../lib/nickname';

/** Live nickname from localStorage + cross-tab / post-update events. */
export function useNickname(fallback?: string): string {
  const [nickname, setNickname] = useState(() => getNickname() || fallback || '');

  useEffect(() => {
    setNickname(getNickname() || fallback || '');
    return subscribeNickname(() => {
      setNickname(getNickname() || fallback || '');
    });
  }, [fallback]);

  return nickname;
}