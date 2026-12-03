import type { ProviderLaunchData, ProviderSignals } from '../checkout.models';

export const RAZORPAY_SCRIPT_URL =
  'https://checkout.razorpay.com/v1/checkout.js';

interface RazorpayInstance {
  open(): void;
  on(event: string, callback: () => void): void;
}
type RazorpayConstructor = new (
  config: Record<string, unknown>,
) => RazorpayInstance;

async function loadScript(url: string): Promise<void> {
  if (url !== RAZORPAY_SCRIPT_URL)
    throw new Error('Provider launch was blocked.');
  if ((window as Window & { Razorpay?: RazorpayConstructor }).Razorpay) return;
  await new Promise<void>((resolve, reject) => {
    const script = document.createElement('script');
    script.src = url;
    script.async = true;
    script.referrerPolicy = 'no-referrer';
    script.addEventListener('load', () => resolve(), { once: true });
    script.addEventListener(
      'error',
      () => reject(new Error('Payment provider is unavailable.')),
      { once: true },
    );
    document.head.append(script);
  });
}

export async function launchRazorpay(
  data: ProviderLaunchData,
  signals: ProviderSignals,
): Promise<void> {
  if (data.sdkUrl !== RAZORPAY_SCRIPT_URL)
    throw new Error('Provider launch was blocked.');
  await loadScript(data.sdkUrl);
  const Constructor = (window as Window & { Razorpay?: RazorpayConstructor })
    .Razorpay;
  if (!Constructor) throw new Error('Payment provider is unavailable.');
  const instance = new Constructor({
    ...data.config,
    handler: () => signals.success(),
    modal: { ondismiss: () => signals.dismiss() },
  });
  instance.on('payment.failed', () => signals.failure());
  instance.open();
}
