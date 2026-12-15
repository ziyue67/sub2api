import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import Select from '@/components/common/Select.vue'
import type { ApiKey, ApiKeyGroupRouting } from '@/types'
import { cloneGroupRouting, legacyGroupRouting, validGroupRouting } from '@/utils/keyGroupRouting'
import { getKeyGroupProvider } from '@/utils/keyGroupProviders'
import KeyGroupRoutingEditor from '../KeyGroupRoutingEditor.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ cachedPublicSettings: null }) }))

const groups = [{ value: 1, label: 'First', rate: 1, userRate: null }, { value: 2, label: 'Second', rate: 0.5, userRate: null }]
const policy = (): ApiKeyGroupRouting => ({ strategy: 'lowest_rate', failover: false, routes: [{ group_id: 1, priority: 2, weight: 3, enabled: true, cooldown_seconds: 60 }] })
function render(value: ApiKeyGroupRouting | null = policy()) {
  return mount(KeyGroupRoutingEditor, { props: { modelValue: value, legacy: policy(), groups }, global: { stubs: { Select: true } } })
}

describe('unified group routing', () => {
  it.each(['unknown-provider', '__proto__', 'constructor', 'toString'])('classifies %s as other', (platform) => {
    expect(getKeyGroupProvider(platform)).toBe('other')
  })

  const protocolGroups = [
    { value: 1, label: 'Same name', platform: 'anthropic' as const, rate: 1, userRate: 0 },
    { value: 2, label: 'Same name', platform: 'openai' as const, rate: 0.5, userRate: 0.3 },
    { value: 3, label: 'DeepSeek', platform: 'deepseek' as const, rate: 0.2, userRate: null }
  ]

  it('filters candidates with the provider cards and preserves existing routes', async () => {
    const kimi = { value: 4, label: 'Kimi', platform: 'kimi' }
    const wrapper = mount(KeyGroupRoutingEditor, {
      props: { modelValue: policy(), legacy: policy(), groups: [...protocolGroups, kimi] },
      global: { stubs: { Select: true } }
    })
    const domestic = () => wrapper.get('[data-testid="routing-provider-domestic"]')
    const platform = () => wrapper.get<HTMLSelectElement>('[data-testid="routing-platform"]')
    const candidateIds = () => wrapper.getComponent(Select).props('options').map((g: { value: number }) => g.value)

    expect(wrapper.get('[data-testid="routing-provider-other"]').attributes('disabled')).toBeDefined()
    expect(candidateIds()).toEqual([1, 2, 3, 4])

    await domestic().trigger('click')
    expect(domestic().attributes('aria-pressed')).toBe('true')
    expect(domestic().findAll('svg')).toHaveLength(2)
    expect(platform().findAll('option').map(option => option.element.value)).toEqual(['', 'deepseek', 'kimi'])
    expect(candidateIds()).toEqual([1, 3, 4])

    await platform().setValue('kimi')
    expect(candidateIds()).toEqual([1, 4])
    await wrapper.get('[data-testid="routing-provider-all"]').trigger('click')
    expect(domestic().attributes('aria-pressed')).toBe('false')
    expect(platform().element.value).toBe('')
    expect(candidateIds()).toEqual([1, 2, 3, 4])

    await domestic().trigger('click')
    await wrapper.setProps({ groups: protocolGroups.slice(0, 2) })
    expect(domestic().attributes('disabled')).toBeDefined()
    expect(domestic().attributes('aria-pressed')).toBe('false')
    expect(candidateIds()).toEqual([1, 2])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('filters additions by exact platform without changing existing routes', async () => {
    const wrapper = mount(KeyGroupRoutingEditor, { props: { modelValue: policy(), legacy: policy(), groups: protocolGroups }, global: { stubs: { Select: true } } })
    await wrapper.get('[data-testid="routing-platform"]').setValue('openai')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.getComponent(Select).props('options').map((g: { value: number }) => g.value)).toEqual([1, 2])
    wrapper.getComponent('[data-testid="routing-add"]').vm.$emit('update:modelValue', 2)
    const next = wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting
    expect(next.routes.map(r => r.group_id)).toEqual([1, 2])
    expect(next.routes[0]).toEqual(policy().routes[0])
    await wrapper.setProps({ modelValue: next })
    expect(wrapper.find('[data-testid="routing-add"]').exists()).toBe(false)
    await wrapper.get('[data-testid="routing-platform"]').setValue('deepseek')
    expect(wrapper.findAllComponents(Select)[1].props('options').map((g: { value: number }) => g.value)).toEqual([2, 3])
  })

  it('keeps explicit All on refresh and falls back when a provider disappears during creation', async () => {
    const wrapper = mount(KeyGroupRoutingEditor, {
      props: { creating: true, modelValue: policy(), legacy: policy(), groups: [...protocolGroups].reverse() },
      global: { stubs: { Select: true } }
    })
    const card = (provider: string) => wrapper.get(`[data-testid="routing-provider-${provider}"]`)
    expect(card('anthropic').attributes('aria-pressed')).toBe('true')
    await wrapper.setProps({ groups: protocolGroups.slice(1) })
    expect(card('openai').attributes('aria-pressed')).toBe('true')
    await card('all').trigger('click')
    await wrapper.setProps({ groups: [...protocolGroups] })
    expect(card('all').attributes('disabled')).toBeDefined()
    expect(wrapper.getComponent(Select).props('options')).toHaveLength(3)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('compares draft groups inline, searches notes and clears search on provider changes', async () => {
    const routes = [{ ...policy().routes[0], cooldown_seconds: 0 }]
    const choices = Array.from({ length: 6 }, (_, i) => ({
      value: i + 1, label: 'Line ' + (i + 1), description: 'Note ' + i,
      platform: i === 5 ? 'openai' : 'anthropic', rate: 0.8
    }))
    const wrapper = mount(KeyGroupRoutingEditor, {
      props: { creating: true, modelValue: { ...policy(), routes }, legacy: policy(), groups: choices },
      global: { stubs: { Select: true } }
    })
    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(5)
    expect(wrapper.get('input[type="radio"]:checked').attributes('value')).toBe('1')
    await wrapper.get('input[type="search"]').setValue('note 3')
    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(1)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.get('input[type="radio"]').setValue()
    expect((wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting).routes[0].group_id).toBe(4)
    await wrapper.get('[data-testid="routing-provider-openai"]').trigger('click')
    await wrapper.get('[data-testid="routing-provider-anthropic"]').trigger('click')
    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(5)
  })

  it('adds an explicit cross-provider choice, never the first unused group on open', async () => {
    const wrapper = mount(KeyGroupRoutingEditor, {
      props: { creating: true, modelValue: policy(), legacy: policy(), groups: protocolGroups },
      global: { plugins: [createPinia()], stubs: { teleport: true, transition: false } }
    })
    await wrapper.get('[data-testid="routing-add"] .select-trigger').trigger('click')
    expect(wrapper.findAll('[role="option"]')).toHaveLength(2)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.get('.select-search-input').setValue('DeepSeek')
    await wrapper.get('[role="option"]').trigger('click')
    const next = wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting
    expect(next.routes.map(r => r.group_id)).toEqual([1, 3])
    expect(next.routes[0]).toEqual(policy().routes[0])
    await wrapper.setProps({ modelValue: next })
    expect(wrapper.get('[data-testid="routing-provider-domestic"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="routing-provider-anthropic"]').attributes('disabled')).toBeDefined()
  })

  it('shows and searches group notes without adding a row for blank notes', async () => {
    const choices = protocolGroups.map((group, index) => ({ ...group, description: [' Fast lane ', 'Batch only', '  '][index] }))
    const wrapper = mount(KeyGroupRoutingEditor, {
      props: { modelValue: policy(), legacy: policy(), groups: choices },
      global: { plugins: [createPinia()], stubs: { teleport: true, transition: false } }
    })
    expect(wrapper.get('.select-trigger').text()).toContain('Fast lane')
    await wrapper.get('.select-trigger').trigger('click')
    const options = wrapper.findAll('[role="option"]')
    expect(options[0].get('[title="Fast lane"]').text()).toContain('Fast lane')
    expect(options[1].text()).toContain('Batch only')
    expect(options[2].find('[title]').exists()).toBe(false)
    await wrapper.get('.select-search-input').setValue('batch')
    expect(wrapper.findAll('[role="option"]')).toHaveLength(1)
    expect(wrapper.get('[role="option"]').text()).toContain('Batch only')
  })

  it('shows explicit platform and user rates in the selected row and searchable dropdown', async () => {
    const wrapper = mount(KeyGroupRoutingEditor, { props: { modelValue: policy(), legacy: policy(), groups: protocolGroups }, global: { plugins: [createPinia()], stubs: { teleport: true, transition: false } } })
    expect(wrapper.get('[data-testid="routing-row"]').text()).toContain('0x')
    expect(wrapper.get('[data-testid="routing-row"]').text()).toContain('Anthropic')
    await wrapper.get('.select-trigger').trigger('click')
    const options = wrapper.findAll('[role="option"]')
    expect(options[1].text()).toContain('0.3x')
    expect(options[1].text()).toContain('OpenAI')
    await wrapper.get('.select-search-input').setValue('Same name')
    expect(wrapper.findAll('[role="option"]')).toHaveLength(2)
  })

  it('can filter legacy keys without converting them or losing unknown selected groups', async () => {
    const legacy = { ...policy(), routes: [{ ...policy().routes[0], group_id: 999 }] }
    const wrapper = mount(KeyGroupRoutingEditor, { props: { modelValue: null, legacy, groups: protocolGroups }, global: { stubs: { Select: true } } })
    await wrapper.get('[data-testid="routing-platform"]').setValue('openai')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.getComponent(Select).props('options')).toEqual(expect.arrayContaining([expect.objectContaining({ value: 999, label: '#999', disabled: true })]))
  })

  it('shows one list and preserves route settings across strategy changes', async () => {
    const wrapper = render({ ...policy(), routes: [policy().routes[0], { ...policy().routes[0], group_id: 2 }] })
    const original = wrapper.props('modelValue')!
    expect(wrapper.findAll('[data-testid="key-group-routing"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="key-additional-groups"]').exists()).toBe(false)
    await wrapper.get('[data-testid="routing-strategy"]').setValue('priority_weighted')
    const next = wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting
    expect(next.strategy).toBe('priority_weighted')
    expect(next.routes).toEqual(original.routes)
    await wrapper.setProps({ modelValue: next })
    await wrapper.get('[data-testid="routing-strategy"]').setValue('lowest_rate')
    expect((wrapper.emitted('update:modelValue')![1][0] as ApiKeyGroupRouting).routes).toEqual(next.routes)
  })

  it('does not convert legacy keys just by opening the editor', async () => {
    const wrapper = render(null)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.find('[data-testid="routing-add"]').exists()).toBe(false)
    expect(wrapper.get('input[type="checkbox"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="routing-strategy"]').setValue('lowest_rate')
    expect((wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting).routes).toEqual(policy().routes)
  })

  it('adds unique candidates and updates only one policy', async () => {
    const initial = policy()
    const wrapper = render(initial)
    wrapper.getComponent('[data-testid="routing-add"]').vm.$emit('update:modelValue', 2)
    const next = wrapper.emitted('update:modelValue')![0][0] as ApiKeyGroupRouting
    expect(next.routes.map(route => route.group_id)).toEqual([1, 2])
    expect(initial.routes).toHaveLength(1)
    await wrapper.setProps({ modelValue: next })
    expect(wrapper.find('[data-testid="routing-add"]').exists()).toBe(false)
    await wrapper.get('[data-testid="routing-failover"]').setValue(true)
    expect((wrapper.emitted('update:modelValue')![1][0] as ApiKeyGroupRouting).failover).toBe(true)
  })

  it('retains all legacy candidates for explicit conversion without mutating the key', () => {
    const key = { group_id: 1, group_ids: [1, 2], group_routes: [{ ...policy().routes[0], group_id: 3 }] } as ApiKey
    const preview = legacyGroupRouting(key)
    expect(preview.routes.map(route => route.group_id)).toEqual([3, 1, 2])
    expect(preview.strategy).toBe('priority_weighted')
    preview.routes[0].enabled = false
    expect(key.group_routes[0].enabled).toBe(true)
  })

  it('rejects duplicate groups and invalid numeric controls', () => {
    const p = policy()
    expect(validGroupRouting(p)).toBe(true)
    p.routes.push({ ...p.routes[0] })
    expect(validGroupRouting(p)).toBe(false)
    const bad = cloneGroupRouting(policy())
    bad.routes[0].weight = 0
    expect(validGroupRouting(bad)).toBe(false)
  })
})
