const int4Max = 2147483647

export function isRoutePriority(value: unknown): boolean {
  return typeof value === 'number' && Number.isInteger(value) &&
    value >= -2147483648 && value <= int4Max
}

export function isRouteTimeout(value: unknown): boolean {
  return typeof value === 'number' && isRoutePriority(value) && (value === -1 || value > 0)
}

// The API omits nullable fields. Always replace both fields in the shared form.
export function routeEditValues<T extends { provider_id?: number | null; target_model?: string | null }>(record: T) {
  return {
    ...record,
    provider_id: record.provider_id ?? undefined,
    target_model: record.target_model ?? '',
  }
}
