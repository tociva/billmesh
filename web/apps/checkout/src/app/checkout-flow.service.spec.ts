import { TestBed } from '@angular/core/testing';
import { CheckoutApiService, parseSessionView } from './checkout-api.service';
import { CheckoutConfigService } from './checkout-config.service';
import {
  CHECKOUT_NAVIGATE,
  CHECKOUT_PATH,
  CHECKOUT_SLEEP,
  CheckoutFlowService,
} from './checkout-flow.service';
import type { ProviderSignals } from './checkout.models';
import { ProviderLaunchService } from './provider-launch.service';
import { sessionPayload } from './checkout-fixtures.spec';

describe('CheckoutFlowService', () => {
  let flow: CheckoutFlowService;
  let signals: ProviderSignals | null;
  let api: {
    getSession: ReturnType<typeof vi.fn>;
    getStatus: ReturnType<typeof vi.fn>;
    launch: ReturnType<typeof vi.fn>;
    cancel: ReturnType<typeof vi.fn>;
  };
  const navigate = vi.fn();
  const providerLaunch = vi.fn();

  beforeEach(() => {
    signals = null;
    navigate.mockReset();
    providerLaunch.mockReset();
    providerLaunch.mockImplementation(
      (_data: unknown, value: ProviderSignals) => {
        signals = value;
      },
    );
    api = {
      getSession: vi
        .fn()
        .mockResolvedValue(
          parseSessionView(sessionPayload('requires_payment')),
        ),
      getStatus: vi
        .fn()
        .mockResolvedValue(
          parseSessionView(sessionPayload('requires_payment')),
        ),
      launch: vi.fn().mockResolvedValue({
        adapter: 'razorpay',
        mode: 'sdk',
        sdkUrl: 'https://checkout.razorpay.com/v1/checkout.js',
        config: {},
      }),
      cancel: vi
        .fn()
        .mockResolvedValue(parseSessionView(sessionPayload('cancelled'))),
    };
    TestBed.configureTestingModule({
      providers: [
        CheckoutFlowService,
        { provide: CheckoutApiService, useValue: api },
        {
          provide: ProviderLaunchService,
          useValue: {
            launch: providerLaunch,
          },
        },
        {
          provide: CheckoutConfigService,
          useValue: {
            value: {
              assetOrigins: ['https://assets.billme.sh'],
              pollDelaysMs: [0, 0],
              apiBaseUrl: 'https://api.example',
              releaseId: 'test-release',
            },
          },
        },
        { provide: CHECKOUT_PATH, useValue: '/session/' + 'a'.repeat(40) },
        { provide: CHECKOUT_NAVIGATE, useValue: navigate },
        {
          provide: CHECKOUT_SLEEP,
          useValue: vi.fn().mockResolvedValue(undefined),
        },
      ],
    });
    flow = TestBed.inject(CheckoutFlowService);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('loads only the authoritative session and renders requires-payment', async () => {
    window.history.replaceState({}, '', '/session/fake?status=completed');
    await flow.initialize();
    expect(flow.state()).toBe('requires_payment');
    expect(api.getSession).toHaveBeenCalledWith('a'.repeat(40));
    expect(navigate).not.toHaveBeenCalled();
  });

  it('treats every provider callback as a refresh signal', async () => {
    api.getStatus
      .mockResolvedValueOnce(parseSessionView(sessionPayload('processing')))
      .mockResolvedValueOnce(parseSessionView(sessionPayload('completed')));
    await flow.initialize();
    await flow.launch();
    signals?.success();
    await vi.waitFor(() => expect(flow.state()).toBe('completed'));
    expect(navigate).toHaveBeenCalledWith('https://app.example/success');
  });

  it('does not interpret provider dismissal as cancellation', async () => {
    await flow.initialize();
    await flow.launch();
    signals?.dismiss();
    await vi.waitFor(() => expect(flow.state()).toBe('requires_payment'));
    expect(navigate).not.toHaveBeenCalled();
  });

  it('redirects to cancel only after authoritative cancellation', async () => {
    await flow.initialize();
    await flow.cancel();
    expect(flow.state()).toBe('cancelled');
    expect(navigate).toHaveBeenCalledWith('https://app.example/cancel');
  });

  it('deduplicates launch in one tab and relies on the server idempotency boundary across tabs', async () => {
    let release: (() => void) | undefined;
    api.launch.mockImplementation(
      () =>
        new Promise((resolve) => {
          release = () =>
            resolve({
              adapter: 'razorpay',
              mode: 'sdk',
              sdkUrl: '',
              config: {},
            });
        }),
    );
    await flow.initialize();
    const first = flow.launch();
    const second = flow.launch();
    expect(api.launch).toHaveBeenCalledOnce();
    release?.();
    await Promise.all([first, second]);
  });

  it('offers offline recovery without exposing raw errors', async () => {
    vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
    api.getSession.mockRejectedValue(new Error('provider secret raw failure'));
    await flow.initialize();
    expect(flow.state()).toBe('offline');
    expect(flow.message()).not.toContain('provider secret');
  });

  it('treats an expired URL as terminal and never launches a provider', async () => {
    api.getSession.mockResolvedValue(
      parseSessionView(sessionPayload('expired')),
    );
    await flow.initialize();
    await flow.launch();

    expect(flow.state()).toBe('expired');
    expect(api.launch).not.toHaveBeenCalled();
    expect(providerLaunch).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('keeps processing through a delayed webhook and redirects only after completion', async () => {
    api.getStatus
      .mockResolvedValueOnce(parseSessionView(sessionPayload('processing')))
      .mockResolvedValueOnce(parseSessionView(sessionPayload('processing')))
      .mockResolvedValueOnce(parseSessionView(sessionPayload('completed')));
    await flow.initialize();
    await flow.launch();
    signals?.success();

    await vi.waitFor(() => expect(flow.state()).toBe('completed'));
    expect(api.getStatus).toHaveBeenCalledTimes(3);
    expect(navigate).toHaveBeenCalledOnce();
    expect(navigate).toHaveBeenCalledWith('https://app.example/success');
  });

  it('recovers from a provider outage by reloading authoritative state', async () => {
    providerLaunch.mockRejectedValueOnce(
      new Error('provider endpoint unavailable'),
    );
    await flow.initialize();
    await flow.launch();
    expect(flow.state()).toBe('failed');
    expect(flow.message()).not.toContain('provider endpoint');

    api.getSession.mockResolvedValueOnce(
      parseSessionView(sessionPayload('requires_payment')),
    );
    await flow.retry();
    expect(flow.state()).toBe('requires_payment');
    expect(api.getSession).toHaveBeenCalledTimes(2);
  });

  it('keeps refresh retries on the same opaque session without relaunching payment', async () => {
    await flow.initialize();
    await Promise.all([flow.retry(), flow.retry()]);

    expect(api.getSession).toHaveBeenCalledTimes(3);
    expect(api.getSession).toHaveBeenNthCalledWith(1, 'a'.repeat(40));
    expect(api.getSession).toHaveBeenNthCalledWith(2, 'a'.repeat(40));
    expect(api.getSession).toHaveBeenNthCalledWith(3, 'a'.repeat(40));
    expect(api.launch).not.toHaveBeenCalled();
  });
});
