import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { CheckoutAppComponent } from './checkout-app.component';
import { parseSessionView } from './checkout-api.service';
import { CheckoutFlowService } from './checkout-flow.service';
import type { CheckoutViewState } from './checkout.models';
import { sessionPayload } from './checkout-fixtures.spec';

describe('CheckoutAppComponent', () => {
  const state = signal<CheckoutViewState>('loading');
  const session = signal(parseSessionView(sessionPayload('requires_payment')));
  const flow = {
    state,
    session,
    message: signal('Loading secure checkout…'),
    busy: () => ['loading', 'launching', 'processing'].includes(state()),
    initialize: vi.fn(),
    launch: vi.fn(),
    cancel: vi.fn(),
    retry: vi.fn(),
  };

  beforeEach(async () => {
    state.set('loading');
    flow.message.set('Loading secure checkout…');
    vi.clearAllMocks();
    await TestBed.configureTestingModule({
      imports: [CheckoutAppComponent],
      providers: [{ provide: CheckoutFlowService, useValue: flow }],
    }).compileComponents();
  });

  it.each([
    'loading',
    'requires_payment',
    'launching',
    'processing',
    'completed',
    'failed',
    'cancelled',
    'expired',
    'offline',
  ] as CheckoutViewState[])('renders an accessible %s state', (value) => {
    state.set(value);
    flow.message.set(`State ${value}`);
    const fixture = TestBed.createComponent(CheckoutAppComponent);
    fixture.detectChanges();
    const root = fixture.nativeElement as HTMLElement;
    expect(root.querySelector('[aria-live="polite"]')?.textContent).toContain(
      `State ${value}`,
    );
    expect(root.querySelector('h1')).not.toBeNull();
    expect(root.querySelector('main')).not.toBeNull();
  });

  it('uses keyboard-native controls and contains no provider identity', () => {
    state.set('requires_payment');
    const fixture = TestBed.createComponent(CheckoutAppComponent);
    fixture.detectChanges();
    const buttons = Array.from(
      (fixture.nativeElement as HTMLElement).querySelectorAll('button'),
    );
    expect(buttons).toHaveLength(2);
    expect(buttons.every((button) => button.type === 'button')).toBe(true);
    expect(fixture.nativeElement.textContent).not.toContain('Razorpay');
  });

  it('moves focus to the announced status after a state change', async () => {
    const fixture = TestBed.createComponent(CheckoutAppComponent);
    fixture.detectChanges();
    state.set('processing');
    fixture.detectChanges();
    await new Promise<void>((resolve) => queueMicrotask(() => resolve()));
    expect(document.activeElement).toBe(
      (fixture.nativeElement as HTMLElement).querySelector(
        '[data-checkout-status]',
      ),
    );
  });

  it.each([320, 375, 768, 1440])(
    'keeps the complete checkout controls available at a %ipx viewport',
    (width) => {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        value: width,
      });
      state.set('requires_payment');
      const fixture = TestBed.createComponent(CheckoutAppComponent);
      fixture.detectChanges();
      const root = fixture.nativeElement as HTMLElement;

      expect(root.querySelector('.checkout-shell')).not.toBeNull();
      expect(root.querySelector('.checkout-card')).not.toBeNull();
      expect(root.querySelector('.summary')).not.toBeNull();
      expect(root.querySelectorAll('.actions button')).toHaveLength(2);
      expect(root.textContent).toContain('Daybook');
      expect(root.textContent).toContain('Growth');
    },
  );

  it('refreshes authoritative state after online and back-navigation events', () => {
    const fixture = TestBed.createComponent(CheckoutAppComponent);
    fixture.detectChanges();
    expect(flow.initialize).toHaveBeenCalledOnce();

    window.dispatchEvent(new Event('online'));
    window.dispatchEvent(new Event('pageshow'));
    expect(flow.retry).toHaveBeenCalledTimes(2);

    fixture.destroy();
    window.dispatchEvent(new Event('online'));
    expect(flow.retry).toHaveBeenCalledTimes(2);
  });
});
