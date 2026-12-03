import type { CheckoutDisplayModel } from './checkout.models';

const fallbackAccent = '#3157d5';
const text = (value: unknown, maximum: number, fallback: string): string =>
  typeof value === 'string' && value.trim().length > 0
    ? value.trim().slice(0, maximum)
    : fallback;

export function sanitizeDisplayModel(
  model: CheckoutDisplayModel,
  assetOrigins: readonly string[],
): CheckoutDisplayModel {
  let logoUrl: string | null = null;
  if (model.merchant.logoUrl && model.merchant.logoUrl.length <= 2048) {
    try {
      const parsed = new URL(model.merchant.logoUrl);
      if (
        parsed.protocol === 'https:' &&
        assetOrigins.includes(parsed.origin) &&
        !parsed.username &&
        !parsed.password
      )
        logoUrl = parsed.href;
    } catch {
      logoUrl = null;
    }
  }
  return {
    merchant: {
      displayName: text(model.merchant.displayName, 80, 'Merchant'),
      logoUrl,
      accentColor: /^#[0-9a-fA-F]{6}$/.test(model.merchant.accentColor)
        ? model.merchant.accentColor
        : fallbackAccent,
    },
    productName: text(model.productName, 120, 'Product'),
    itemName: text(model.itemName, 120, 'Purchase'),
    itemDescription: model.itemDescription
      ? text(model.itemDescription, 240, '') || null
      : null,
    amountMinor: /^\d{1,20}$/.test(model.amountMinor) ? model.amountMinor : '0',
    currency: /^[A-Z]{3}$/.test(model.currency) ? model.currency : 'USD',
  };
}
