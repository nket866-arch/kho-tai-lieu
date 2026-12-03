<script setup>
defineProps({
  modelValue: {
    type: String,
    default: ''
  },
  scopeLabel: {
    type: String,
    default: 'Tất cả tài liệu'
  }
})

const emit = defineEmits(['update:modelValue'])
</script>

<template>
  <div class="search-bar">
    <div class="search-input-wrap">
      <svg class="search-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path
          d="M9 15.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13Zm7.5 1-3.6-3.6"
          stroke="currentColor"
          stroke-width="1.7"
          stroke-linecap="round"
        />
      </svg>
      <input
        :value="modelValue"
        type="search"
        class="search-input"
        placeholder="Tìm theo tên hoặc nội dung tài liệu..."
        aria-label="Tìm theo tên hoặc nội dung tài liệu"
        @input="emit('update:modelValue', $event.target.value)"
      />
    </div>
    <span class="search-scope" :title="`Đang lọc theo tên trong: ${scopeLabel}`">
      Trong: <strong>{{ scopeLabel }}</strong>
    </span>
  </div>
</template>
