<script setup>
import { computed, nextTick, reactive, ref, watch } from 'vue'

const props = defineProps({
  folders: {
    type: Array,
    default: () => []
  },
  selectedFolderId: {
    type: String,
    default: null
  },
  loading: {
    type: Boolean,
    default: false
  },
  error: {
    type: String,
    default: ''
  }
})

const emit = defineEmits(['select-folder', 'rename-folder'])

const expandedMap = reactive({})
const editingFolderId = ref(null)
const editingName = ref('')
const renameInputRef = ref(null)

const folderById = computed(() => {
  const map = new Map()
  for (const folder of props.folders) {
    map.set(folder.id, folder)
  }
  return map
})

const childrenByParent = computed(() => {
  const map = new Map()
  for (const folder of props.folders) {
    const key = folder.parent_id || '__root__'
    if (!map.has(key)) {
      map.set(key, [])
    }
    map.get(key).push(folder)
  }
  return map
})

watch(
  () => props.selectedFolderId,
  (newId) => {
    if (!newId || newId === 'root') return
    let current = folderById.value.get(newId)
    while (current && current.parent_id) {
      expandedMap[current.parent_id] = true
      current = folderById.value.get(current.parent_id)
    }
  },
  { immediate: true }
)

watch(
  () => props.folders,
  (list) => {
    for (const folder of list) {
      if (folder.parent_id && expandedMap[folder.parent_id] === undefined) {
        expandedMap[folder.parent_id] = true
      }
    }
  },
  { immediate: true }
)

function hasChildren(folderId) {
  return (childrenByParent.value.get(folderId) || []).length > 0
}

function isExpanded(folderId) {
  return expandedMap[folderId] !== false
}

function toggleExpand(folderId) {
  expandedMap[folderId] = !isExpanded(folderId)
}

async function startRename(folder) {
  editingFolderId.value = folder.id
  editingName.value = folder.name
  await nextTick()
  const el = Array.isArray(renameInputRef.value)
    ? renameInputRef.value[0]
    : renameInputRef.value
  el?.focus()
  el?.select()
}

function cancelRename() {
  editingFolderId.value = null
  editingName.value = ''
}

function submitRename(folder) {
  const trimmed = editingName.value.trim()
  if (!trimmed || trimmed === folder.name) {
    cancelRename()
    return
  }
  emit('rename-folder', { id: folder.id, name: trimmed })
  cancelRename()
}

const visibleNodes = computed(() => {
  const result = []
  function walk(parentKey, depth) {
    const children = childrenByParent.value.get(parentKey) || []
    for (const folder of children) {
      const expandable = hasChildren(folder.id)
      const expanded = isExpanded(folder.id)
      result.push({
        ...folder,
        depth,
        expandable,
        expanded
      })
      if (expandable && expanded) {
        walk(folder.id, depth + 1)
      }
    }
  }
  walk('__root__', 0)
  return result
})
</script>

<template>
  <nav class="sidebar-nav" aria-label="Cây thư mục">
    <div v-if="loading" class="state-box">Đang tải thư mục...</div>
    <div v-else-if="error" class="state-box state-error">
      Không thể tải thư mục: {{ error }}
    </div>
    <div v-else class="folder-list">
      <button
        type="button"
        class="folder-item"
        :class="{ active: selectedFolderId === null }"
        @click="emit('select-folder', null)"
      >
        <svg class="nav-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
          <path
            d="M5.5 3.5h6l3 3v10a1 1 0 0 1-1 1h-8a1 1 0 0 1-1-1v-12a1 1 0 0 1 1-1Z"
            stroke="currentColor"
            stroke-width="1.5"
          />
          <path d="M7.5 10h5M7.5 13h3.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
        </svg>
        <span class="folder-label">Tất cả tài liệu</span>
      </button>

      <button
        type="button"
        class="folder-item"
        :class="{ active: selectedFolderId === 'root' }"
        @click="emit('select-folder', 'root')"
      >
        <svg class="nav-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
          <path
            d="M3 5.5A1.5 1.5 0 0 1 4.5 4h3.2l1.6 1.6h6.2A1.5 1.5 0 0 1 17 7.1v7.4a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-9Z"
            stroke="currentColor"
            stroke-width="1.5"
          />
        </svg>
        <span class="folder-label">Thư mục gốc</span>
      </button>

      <div class="sidebar-divider"></div>

      <div v-if="visibleNodes.length === 0" class="sidebar-empty">
        Chưa có thư mục nào
      </div>

      <div
        v-for="folder in visibleNodes"
        :key="folder.id"
        class="folder-tree-row"
        :style="{ paddingLeft: `${folder.depth * 16}px` }"
      >
        <button
          v-if="folder.expandable"
          type="button"
          class="tree-toggle"
          :aria-label="folder.expanded ? 'Thu gọn thư mục' : 'Mở rộng thư mục'"
          @click.stop="toggleExpand(folder.id)"
        >
          <svg viewBox="0 0 16 16" fill="none" class="chevron-icon" :class="{ rotated: folder.expanded }">
            <path d="M6 4.5 10 8l-4 3.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
        </button>
        <span v-else class="tree-toggle-spacer" aria-hidden="true"></span>

        <form
          v-if="editingFolderId === folder.id"
          class="folder-rename-form"
          @submit.prevent="submitRename(folder)"
        >
          <input
            ref="renameInputRef"
            v-model="editingName"
            type="text"
            class="folder-rename-input"
            aria-label="Tên thư mục mới"
            @keydown.esc.prevent="cancelRename"
          />
          <button type="submit" class="btn-rename-action save" title="Lưu tên mới" aria-label="Lưu">
            ✓
          </button>
          <button
            type="button"
            class="btn-rename-action cancel"
            title="Hủy"
            aria-label="Hủy"
            @click="cancelRename"
          >
            ✕
          </button>
        </form>

        <template v-else>
          <button
            type="button"
            class="folder-item folder-node-btn"
            :class="{ active: selectedFolderId === folder.id }"
            :title="folder.name"
            @click="emit('select-folder', folder.id)"
          >
            <svg
              class="nav-icon folder-svg"
              :class="{ filled: selectedFolderId === folder.id || folder.expandable }"
              viewBox="0 0 20 20"
              fill="none"
              aria-hidden="true"
            >
              <path
                d="M3 5.5A1.5 1.5 0 0 1 4.5 4h3.2l1.6 1.6h6.2A1.5 1.5 0 0 1 17 7.1v7.4a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-9Z"
                stroke="currentColor"
                stroke-width="1.5"
              />
            </svg>
            <span class="folder-label">{{ folder.name }}</span>
          </button>

          <button
            type="button"
            class="btn-folder-rename"
            :title="`Đổi tên ${folder.name}`"
            :aria-label="`Đổi tên ${folder.name}`"
            @click.stop="startRename(folder)"
          >
            <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
              <path
                d="M11.4 2.6a1.4 1.4 0 0 1 2 2L5.6 12.4l-2.8.8.8-2.8 7.8-7.8Z"
                stroke="currentColor"
                stroke-width="1.4"
                stroke-linejoin="round"
              />
            </svg>
          </button>
        </template>
      </div>
    </div>
  </nav>
</template>
