export function formatMinorUnits(
  amountMinor: string,
  currency: string,
  locale?: string,
): string {
  if (!/^\d+$/.test(amountMinor) || !/^[A-Z]{3}$/.test(currency))
    throw new Error('Invalid money value.');
  const amount = BigInt(amountMinor);
  const currencyFormatter = new Intl.NumberFormat(locale, {
    style: 'currency',
    currency,
  });
  const digits = currencyFormatter.resolvedOptions().maximumFractionDigits ?? 2;
  const divisor = 10n ** BigInt(digits);
  const major = amount / divisor;
  const minor = (amount % divisor).toString().padStart(digits, '0');
  const wholeFormatter = new Intl.NumberFormat(locale, {
    style: 'currency',
    currency,
    minimumFractionDigits: 0,
    maximumFractionDigits: 0,
  });
  const parts = wholeFormatter.formatToParts(major);
  if (digits === 0) return parts.map((part) => part.value).join('');
  const decimal =
    new Intl.NumberFormat(locale)
      .formatToParts(1.1)
      .find((part) => part.type === 'decimal')?.value ?? '.';
  let lastNumeric = -1;
  parts.forEach((part, index) => {
    if (part.type === 'integer' || part.type === 'group') lastNumeric = index;
  });
  parts.splice(
    lastNumeric + 1,
    0,
    { type: 'decimal', value: decimal },
    { type: 'fraction', value: minor },
  );
  return parts.map((part) => part.value).join('');
}
