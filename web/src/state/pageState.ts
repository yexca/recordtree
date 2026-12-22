import { Dispatch, SetStateAction, useCallback, useState } from 'react';

const pageState = new Map<string, unknown>();

/** Like `useState`, but the value survives leaving the page. The setter keeps its identity as long as `key` does. */
export function useCachedState<T>(
  key: string,
  initialValue: T | (() => T),
): readonly [T, Dispatch<SetStateAction<T>>] {
  const [value, setValue] = useState<T>(() => {
    if (pageState.has(key)) return pageState.get(key) as T;
    return initialValue instanceof Function ? initialValue() : initialValue;
  });

  const setCachedValue = useCallback<Dispatch<SetStateAction<T>>>(
    (nextValue) => {
      setValue((currentValue) => {
        const resolvedValue =
          nextValue instanceof Function ? nextValue(currentValue) : nextValue;
        pageState.set(key, resolvedValue);
        return resolvedValue;
      });
    },
    [key],
  );

  return [value, setCachedValue] as const;
}
