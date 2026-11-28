import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { Drive } from '../src/api/types';
import { DriveRow } from '../src/pages/overview/Drives';

const ssd: Drive = {
  device: '/dev/nvme0',
  type: 'nvme',
  model: 'WDC PC SN530 SDBPNPZ-512G-1002',
  capacity: 512110190592,
  rotational: false,
  passed: true,
  temperature: 36,
  power_on_hours: 20274,
  percent_used: 220,
  bytes_written: 2772796635 * 512000,
  available_spare: 100,
  media_errors: 0,
  critical_warning: 0,
  asleep: false,
  health: 'good',
  notes: ["Past its rated writes: 220% of its rated endurance, by the drive's own estimate. That alone is not a fault."],
};

describe('drive wear', () => {
  it('shows what was written and the share of its rated endurance', () => {
    const { container } = render(<DriveRow d={ssd} now={Date.now() / 1000} mutable={false} />);
    const facts = container.querySelector('.drive > .sub.num')!.textContent!;
    expect(facts).toContain('1.3 PB written · 220% of rated endurance');
    expect(facts).not.toMatch(/worn/);
    expect(screen.getByText('Healthy')).toBeInTheDocument();
    expect(container.querySelector('.drive-notes')).toHaveTextContent("by the drive's own estimate");
    expect(container.querySelector('.drive-problems')).toBeNull();
  });

  it('leaves out what an older agent does not report', () => {
    const { container } = render(<DriveRow d={{ ...ssd, bytes_written: undefined, percent_used: 12, notes: undefined }} now={Date.now() / 1000} mutable={false} />);
    const facts = container.querySelector('.drive > .sub.num')!.textContent!;
    expect(facts).toContain('12% of rated endurance');
    expect(facts).not.toContain('written');
    expect(container.querySelector('.drive-notes')).toBeNull();
  });
});
