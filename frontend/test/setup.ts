import '@testing-library/jest-dom/vitest';
import { afterEach } from 'vitest';
import { forgetPolls } from '../src/hooks/usePoll';

afterEach(forgetPolls);

if (typeof window.PointerEvent === 'undefined') {
  (window as unknown as { PointerEvent: typeof MouseEvent }).PointerEvent = MouseEvent;
}
