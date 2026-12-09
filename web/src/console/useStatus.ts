import {useCallback, useEffect, useRef, useState} from 'react';
import {engine, errorMessage} from '../api/client';
import type {Status} from '../api/types';

export interface StatusFeed {
  status: Status | null;
  error: string | null;
  refresh: () => void;
}

export function useStatus(): StatusFeed {
  const [status, setStatus] = useState<Status | null>(null);
  const [error, setError] = useState<string | null>(null);
  const timer = useRef<number | undefined>(undefined);
  const poll = useRef<() => void>(() => {});

  const seq = useRef(0);

  // A refresh() mid-flight supersedes the running request, so only the newest
  // one reschedules and the loop never forks.
  poll.current = () => {
    window.clearTimeout(timer.current);
    const mine = ++seq.current;
    engine
      .status()
      .then(s => {
        if (mine !== seq.current) return;
        setStatus(s);
        setError(null);
      })
      .catch(e => mine === seq.current && setError(errorMessage(e)))
      .finally(() => {
        if (mine === seq.current) timer.current = window.setTimeout(() => poll.current(), 1000);
      });
  };

  useEffect(() => {
    poll.current();
    return () => window.clearTimeout(timer.current);
  }, []);

  const refresh = useCallback(() => poll.current(), []);
  return {status, error, refresh};
}
