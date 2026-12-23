import { useEffect } from 'react'
import type { FormInstance } from 'antd'

export function useSingleOptionDefault(
  form: FormInstance,
  field: 'team_id' | 'provider_id',
  options: { id: number }[],
  enabled: boolean,
) {
  useEffect(() => {
    if (enabled && options.length === 1 && form.getFieldValue(field) == null) {
      form.setFieldValue(field, options[0].id)
    }
  }, [form, field, options, enabled])
}
