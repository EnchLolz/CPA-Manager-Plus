import type { KeyboardEvent as ReactKeyboardEvent } from 'react';

type KeyboardEventLike =
  | KeyboardEvent
  | ReactKeyboardEvent<HTMLElement>
  | {
      isComposing?: boolean;
      keyCode?: number;
      nativeEvent?: {
        isComposing?: boolean;
        keyCode?: number;
      };
    };

/**
 * Returns true when a native or React keyboard event is part of an active IME
 * composition session (e.g. confirming or canceling a candidate window).
 *
 * Uses per-event composition flags only so there is no global mutable state
 * that could leak and swallow a subsequent normal Escape/Enter press.
 */
export function isImeComposingKeyEvent(event: KeyboardEventLike): boolean {
  if (('isComposing' in event && event.isComposing === true) || event.keyCode === 229) {
    return true;
  }

  const nativeEvent = 'nativeEvent' in event ? event.nativeEvent : undefined;
  return Boolean(nativeEvent && (nativeEvent.isComposing === true || nativeEvent.keyCode === 229));
}
