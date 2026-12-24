<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  createFolder,
  createNewWorkspaceId,
  deleteDocument,
  deleteDocumentsBulk,
  fetchDocuments,
  fetchFolders,
  fetchHealth,
  getWorkspaceId,
  renameDocument,
  renameFolder,
  searchDocuments,
  setWorkspaceId
} from './api'
import ConverterPanel from './components/ConverterPanel.vue'
import DocumentList from './components/DocumentList.vue'
import FolderTree from './components/FolderTree.vue'
import PreviewPane from './components/PreviewPane.vue'
import SearchBar from './components/SearchBar.vue'
import UploadPanel from './components/UploadPanel.vue'

const healthStatus = ref('Đang kiểm tra kết nối...')
const healthState = ref('checking') // 'checking' | 'ok' | 'error'
const healthOk = computed(() => healthState.value === 'ok')

function markServerReady() {
  healthState.value = 'ok'
  healthStatus.value = 'Sẵn sàng'
}

const folders = ref([])
const foldersLoading = ref(true)
const foldersError = ref('')

const documents = ref([])
const documentsLoading = ref(true)
const documentsError = ref('')

const selectedFolderId = ref(null)
const selectedDocument = ref(null)
const activeView = ref('library') // 'library' | 'converter'
const checkedIds = ref([])
const searchQuery = ref('')
const searchResults = ref([])
const searching = ref(false)
const searchError = ref('')
let searchDebounceTimer = null
let searchAbortController = null

const pendingDelete = ref(null)
const deleting = ref(false)
const deleteError = ref('')

const showCreateFolder = ref(false)
const newFolderName = ref('')
const creatingFolder = ref(false)
const createFolderError = ref('')

const desktopSidebarOpen = ref(true)
const mobileSidebarOpen = ref(false)
const uploadPanelRef = ref(null)

const workspaceId = ref(getWorkspaceId())
const showWorkspaceModal = ref(false)
const workspaceInput = ref(workspaceId.value)
const workspaceError = ref('')
const workspaceCopied = ref(false)

function openWorkspaceModal() {
  workspaceInput.value = workspaceId.value
  workspaceError.value = ''
  workspaceCopied.value = false
  showWorkspaceModal.value = !showWorkspaceModal.value
}

async function copyWorkspaceLink() {
  const url = new URL(window.location.href)
  url.searchParams.set('kho', workspaceId.value)
  try {
    await navigator.clipboard.writeText(url.toString())
    workspaceCopied.value = true
    setTimeout(() => {
      workspaceCopied.value = false
    }, 2000)
  } catch {
    workspaceError.value = 'Không thể tự động sao chép, hãy copy mã kho thủ công.'
  }
}

async function applyWorkspaceId() {
  workspaceError.value = ''
  try {
    workspaceId.value = setWorkspaceId(workspaceInput.value)
    showWorkspaceModal.value = false
    selectedFolderId.value = null
    selectedDocument.value = null
    checkedIds.value = []
    searchQuery.value = ''
    await loadInitialData()
  } catch (err) {
    workspaceError.value = err.message
  }
}

async function handleCreateNewWorkspace() {
  workspaceId.value = createNewWorkspaceId()
  workspaceInput.value = workspaceId.value
  showWorkspaceModal.value = false
  selectedFolderId.value = null
  selectedDocument.value = null
  checkedIds.value = []
  searchQuery.value = ''
  await loadInitialData()
}

const savedWidth = Number(localStorage.getItem('kho_preview_width'))
const previewWidth = ref(
  Number.isFinite(savedWidth) && savedWidth >= 300 && savedWidth <= 900
    ? savedWidth
    : 380
)
const isResizingPreview = ref(false)

const rightColumnStyle = computed(() => ({
  '--preview-width': `${previewWidth.value}px`
}))

function startResizePreview(event) {
  if (window.innerWidth < 1120) return
  event.preventDefault()
  isResizingPreview.value = true
  document.body.style.cursor = 'col-resize'
  document.body.style.userSelect = 'none'

  const onMove = (moveEvent) => {
    const clientX =
      moveEvent.touches && moveEvent.touches.length > 0
        ? moveEvent.touches[0].clientX
        : moveEvent.clientX
    const maxW = Math.max(420, window.innerWidth - 360)
    const nextWidth = Math.min(maxW, Math.max(300, window.innerWidth - clientX))
    previewWidth.value = Math.round(nextWidth)
  }

  const onUp = () => {
    isResizingPreview.value = false
    document.body.style.cursor = ''
    document.body.style.userSelect = ''
    localStorage.setItem('kho_preview_width', String(previewWidth.value))
    window.removeEventListener('mousemove', onMove)
    window.removeEventListener('mouseup', onUp)
    window.removeEventListener('touchmove', onMove)
    window.removeEventListener('touchend', onUp)
  }

  window.addEventListener('mousemove', onMove)
  window.addEventListener('mouseup', onUp)
  window.addEventListener('touchmove', onMove, { passive: true })
  window.addEventListener('touchend', onUp)
}

function resetPreviewWidth() {
  previewWidth.value = 380
  localStorage.setItem('kho_preview_width', '380')
}

onBeforeUnmount(() => {
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
})

function toggleSidebar() {
  if (window.innerWidth < 1000) {
    mobileSidebarOpen.value = !mobileSidebarOpen.value
  } else {
    desktopSidebarOpen.value = !desktopSidebarOpen.value
  }
}

const folderMap = computed(() => {
  const map = new Map()
  for (const folder of folders.value) {
    map.set(folder.id, folder)
  }
  return map
})

const breadcrumbs = computed(() => {
  if (selectedFolderId.value === null) {
    return [{ id: null, label: 'Tất cả tài liệu' }]
  }
  const chain = []
  let currentId = selectedFolderId.value
  while (currentId && currentId !== 'root') {
    const folder = folderMap.value.get(currentId)
    if (!folder) break
    chain.unshift({ id: folder.id, label: folder.name })
    currentId = folder.parent_id
  }
  return [{ id: 'root', label: 'Thư mục gốc' }, ...chain]
})

const currentFolderTitle = computed(() => {
  if (selectedFolderId.value === null) return 'Tất cả tài liệu'
  if (selectedFolderId.value === 'root') return 'Thư mục gốc'
  return folderMap.value.get(selectedFolderId.value)?.name || 'Thư mục hiện tại'
})

const uploadTargetLabel = computed(() => {
  if (selectedFolderId.value === null || selectedFolderId.value === 'root') {
    return 'Thư mục gốc'
  }
  return currentFolderTitle.value
})

const isSearchActive = computed(() => searchQuery.value.trim().length > 0)

const filteredDocuments = computed(() => {
  if (isSearchActive.value) {
    return searchResults.value
  }
  return documents.value
})

const listLoading = computed(() =>
  isSearchActive.value ? searching.value : documentsLoading.value
)

const listError = computed(() =>
  isSearchActive.value ? searchError.value : documentsError.value
)

const emptyListMessage = computed(() => {
  if (isSearchActive.value) {
    return 'Không tìm thấy tài liệu nào có tên hoặc nội dung khớp từ khóa.'
  }
  return 'Thư mục này chưa có tài liệu nào.'
})

async function runContentSearch(queryText) {
  const q = queryText.trim()
  if (!q) {
    searchResults.value = []
    searchError.value = ''
    searching.value = false
    return
  }

  if (searchAbortController) {
    searchAbortController.abort()
  }
  const controller = new AbortController()
  searchAbortController = controller

  searching.value = true
  searchError.value = ''
  try {
    const res = await searchDocuments(q, selectedFolderId.value, controller.signal)
    if (searchAbortController === controller) {
      searchResults.value = res
    }
  } catch (err) {
    if (err.name !== 'AbortError' && searchAbortController === controller) {
      searchError.value = err.message || 'Lỗi khi tìm kiếm tài liệu'
    }
  } finally {
    if (searchAbortController === controller) {
      searching.value = false
    }
  }
}

watch(searchQuery, (newVal) => {
  if (searchDebounceTimer) {
    clearTimeout(searchDebounceTimer)
  }
  if (!newVal.trim()) {
    if (searchAbortController) {
      searchAbortController.abort()
    }
    searchResults.value = []
    searchError.value = ''
    searching.value = false
    return
  }
  searching.value = true
  searchDebounceTimer = setTimeout(() => {
    runContentSearch(newVal)
  }, 280)
})

const selectedDocFolderName = computed(() => {
  if (!selectedDocument.value || !selectedDocument.value.folder_id) {
    return 'Thư mục gốc'
  }
  return folderMap.value.get(selectedDocument.value.folder_id)?.name || 'Không rõ'
})

let initialLoadSeq = 0

function startPageLoader(initial, message) {
  window.__khoPageLoader?.start?.(initial, message)
}

function bumpPageLoader(minProgress, message) {
  window.__khoPageLoader?.bump?.(minProgress, message)
}

function donePageLoader(finalMessage) {
  window.__khoPageLoader?.done?.(finalMessage)
}

async function loadFolders(seq = initialLoadSeq) {
  foldersLoading.value = true
  foldersError.value = ''
  try {
    const data = await fetchFolders()
    if (seq === initialLoadSeq) {
      folders.value = data
      markServerReady()
    }
    return true
  } catch (err) {
    if (seq === initialLoadSeq) {
      foldersError.value = err.message
    }
    return false
  } finally {
    if (seq === initialLoadSeq) {
      foldersLoading.value = false
    }
  }
}

async function loadInitialData() {
  const seq = ++initialLoadSeq
  const maxWakeRetries = 5
  startPageLoader(0.28, 'Đang kết nối máy chủ...')
  healthState.value = 'checking'
  healthStatus.value = 'Đang kiểm tra kết nối...'
  foldersLoading.value = true
  documentsLoading.value = true
  foldersError.value = ''
  documentsError.value = ''

  let healthErrMessage = ''
  try {
    const health = await fetchHealth({
      lite: true,
      retries: maxWakeRetries,
      timeoutMs: 30000,
      onRetry: (attempt) => {
        if (seq === initialLoadSeq) {
          const msg = `Đang đánh thức máy chủ... (${attempt}/${maxWakeRetries})`
          healthState.value = 'checking'
          healthStatus.value = msg
          bumpPageLoader(Math.min(0.66, 0.36 + attempt * 0.06), msg)
        }
      }
    })
    if (seq !== initialLoadSeq) return
    if (health?.status === 'ok') {
      markServerReady()
    } else {
      healthState.value = 'error'
      healthStatus.value = 'Chưa rõ'
    }
  } catch (err) {
    if (seq !== initialLoadSeq) return
    healthErrMessage = err.message || 'Không thể kết nối máy chủ'
    healthState.value = 'checking'
    healthStatus.value = 'Đang tải dữ liệu...'
  }

  bumpPageLoader(0.72, 'Đang tải danh sách tài liệu...')
  try {
    const [foldersOk, docsOk] = await Promise.all([
      loadFolders(seq),
      loadDocuments(selectedFolderId.value, seq)
    ])
    if (seq !== initialLoadSeq) return
    if (foldersOk || docsOk) {
      markServerReady()
    } else if (healthErrMessage) {
      healthState.value = 'error'
      healthStatus.value = `Lỗi: ${healthErrMessage}`
    }
  } finally {
    if (seq === initialLoadSeq) {
      donePageLoader(healthOk.value ? 'Đã sẵn sàng' : 'Hoàn tất')
    }
  }
}

async function loadDocuments(folderId, seq = initialLoadSeq) {
  documentsLoading.value = true
  documentsError.value = ''
  try {
    const data = await fetchDocuments(folderId)
    if (seq === initialLoadSeq) {
      documents.value = data
      markServerReady()
    }
    return true
  } catch (err) {
    if (seq !== initialLoadSeq) return false
    documentsError.value = err.message
    if (err instanceof TypeError || /failed to fetch/i.test(err.message)) {
      healthState.value = 'error'
      healthStatus.value = 'Mất kết nối'
    }
    return false
  } finally {
    if (seq === initialLoadSeq) {
      documentsLoading.value = false
    }
  }
}

async function handleSelectFolder(folderId) {
  activeView.value = 'library'
  selectedFolderId.value = folderId
  selectedDocument.value = null
  checkedIds.value = []
  pendingDelete.value = null
  deleteError.value = ''
  searchQuery.value = ''
  mobileSidebarOpen.value = false
  await loadDocuments(folderId)
}

function handleToggleCheck(docId) {
  if (checkedIds.value.includes(docId)) {
    checkedIds.value = checkedIds.value.filter((id) => id !== docId)
  } else {
    checkedIds.value = [...checkedIds.value, docId]
  }
}

function handleToggleCheckAll(checked) {
  if (checked) {
    checkedIds.value = filteredDocuments.value.map((d) => d.id)
  } else {
    const visibleSet = new Set(filteredDocuments.value.map((d) => d.id))
    checkedIds.value = checkedIds.value.filter((id) => !visibleSet.has(id))
  }
}

function requestDeleteSingle(doc) {
  deleteError.value = ''
  pendingDelete.value = {
    ids: [doc.id],
    label: `tài liệu "${doc.display_name}"`
  }
}

function requestDeleteSelected() {
  if (checkedIds.value.length === 0) return
  deleteError.value = ''
  pendingDelete.value = {
    ids: [...checkedIds.value],
    label: `${checkedIds.value.length} tài liệu đã chọn`
  }
}

async function confirmDelete() {
  if (!pendingDelete.value || pendingDelete.value.ids.length === 0) return
  deleting.value = true
  deleteError.value = ''
  const idsToDelete = pendingDelete.value.ids
  try {
    if (idsToDelete.length === 1) {
      await deleteDocument(idsToDelete[0])
    } else {
      await deleteDocumentsBulk(idsToDelete)
    }

    const deletedSet = new Set(idsToDelete)
    documents.value = documents.value.filter((d) => !deletedSet.has(d.id))
    checkedIds.value = checkedIds.value.filter((id) => !deletedSet.has(id))
    if (selectedDocument.value && deletedSet.has(selectedDocument.value.id)) {
      selectedDocument.value = null
    }
    pendingDelete.value = null
  } catch (err) {
    deleteError.value = err.message || 'Không thể xóa tài liệu'
  } finally {
    deleting.value = false
  }
}

function cancelDelete() {
  pendingDelete.value = null
  deleteError.value = ''
}

async function handleRenameFolder({ id, name }) {
  try {
    await renameFolder(id, name)
    folders.value = await fetchFolders()
  } catch (err) {
    foldersError.value = err.message || 'Không thể đổi tên thư mục'
  }
}

async function handleRenameDocument({ id, displayName }) {
  try {
    const updated = await renameDocument(id, displayName)
    documents.value = documents.value.map((d) => (d.id === id ? updated : d))
    if (selectedDocument.value && selectedDocument.value.id === id) {
      selectedDocument.value = updated
    }
  } catch (err) {
    documentsError.value = err.message || 'Không thể đổi tên tài liệu'
  }
}

function openConverterView() {
  activeView.value = 'converter'
  selectedDocument.value = null
  mobileSidebarOpen.value = false
}

async function handleConvertedSaved(newDoc) {
  if (newDoc) {
    await loadDocuments(selectedFolderId.value)
  }
}

function handleSelectDocument(doc) {
  selectedDocument.value = doc
}

function closePreview() {
  selectedDocument.value = null
}

function handleDocumentUpdated(updatedDoc) {
  if (!updatedDoc || !updatedDoc.id) return
  selectedDocument.value = updatedDoc
  documents.value = documents.value.map((d) => (d.id === updatedDoc.id ? updatedDoc : d))
  if (isSearchActive.value) {
    runSearch(searchQuery.value)
  }
}

function toggleCreateFolder() {
  showCreateFolder.value = !showCreateFolder.value
  createFolderError.value = ''
  if (showCreateFolder.value) {
    newFolderName.value = ''
  }
}

async function submitCreateFolder() {
  const name = newFolderName.value.trim()
  if (!name) {
    createFolderError.value = 'Vui lòng nhập tên thư mục.'
    return
  }

  creatingFolder.value = true
  createFolderError.value = ''
  try {
    const parentId =
      selectedFolderId.value && selectedFolderId.value !== 'root'
        ? selectedFolderId.value
        : null
    await createFolder(name, parentId)
    folders.value = await fetchFolders()
    newFolderName.value = ''
    showCreateFolder.value = false
  } catch (err) {
    createFolderError.value = err.message
  } finally {
    creatingFolder.value = false
  }
}

function handleDocumentUploaded(createdDoc) {
  const matchesCurrent =
    selectedFolderId.value === null ||
    (selectedFolderId.value === 'root' && !createdDoc.folder_id) ||
    createdDoc.folder_id === selectedFolderId.value

  if (matchesCurrent && !documents.value.some((d) => d.id === createdDoc.id)) {
    documents.value = [createdDoc, ...documents.value]
  }
}

onMounted(() => {
  loadInitialData()
})
</script>

<template>
  <div class="app-shell">
    <header class="top-bar">
      <div class="brand-group">
        <button
          type="button"
          class="btn-sidebar-toggle"
          aria-label="Đóng hoặc mở cây thư mục"
          title="Đóng / mở cây thư mục"
          @click="toggleSidebar"
        >
          <svg viewBox="0 0 20 20" fill="none" aria-hidden="true">
            <path d="M3.5 5.5h13M3.5 10h13M3.5 14.5h13" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
          </svg>
        </button>

        <div class="brand-logo" aria-hidden="true">
          <svg viewBox="0 0 20 20" fill="none">
            <path
              d="M3 5.5A1.5 1.5 0 0 1 4.5 4h3.2l1.6 1.6h6.2A1.5 1.5 0 0 1 17 7.1v7.4a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-9Z"
              stroke="currentColor"
              stroke-width="1.6"
            />
          </svg>
        </div>
        <h1 class="brand-title">Kho Tài Liệu</h1>
      </div>

      <SearchBar v-model="searchQuery" :scope-label="currentFolderTitle" />

      <div class="top-status-group">
        <div class="workspace-menu-wrap">
          <button
            type="button"
            class="btn-workspace"
            title="Quản lý mã kho riêng của bạn"
            @click="openWorkspaceModal"
          >
            Kho: {{ workspaceId.slice(0, 10) }}
          </button>

          <div v-if="showWorkspaceModal" class="workspace-popover">
            <div class="workspace-popover-title">Mã kho riêng của bạn</div>
            <p class="workspace-popover-desc">
              Mỗi mã kho có dữ liệu tách biệt hoàn toàn. Lưu lại link hoặc mã này để mở đúng kho của bạn trên thiết bị khác.
            </p>
            <div class="workspace-popover-row">
              <input
                v-model="workspaceInput"
                type="text"
                class="text-input"
                placeholder="Nhập mã kho..."
                @keydown.enter.prevent="applyWorkspaceId"
              />
              <button type="button" class="btn-primary-teal" @click="applyWorkspaceId">
                Mở
              </button>
            </div>
            <p v-if="workspaceError" class="form-error">{{ workspaceError }}</p>
            <div class="workspace-popover-actions">
              <button type="button" class="btn-secondary" @click="copyWorkspaceLink">
                {{ workspaceCopied ? 'Đã sao chép link!' : 'Sao chép link kho' }}
              </button>
              <button type="button" class="btn-secondary" @click="handleCreateNewWorkspace">
                Tạo kho mới
              </button>
            </div>
          </div>
        </div>

        <span
          class="status-pill"
          :class="{
            ok: healthState === 'ok',
            warming: healthState === 'checking',
            err: healthState === 'error'
          }"
          :title="healthStatus"
        >
          <span class="status-dot"></span>
          {{ healthStatus }}
        </span>
        <button type="button" class="btn-refresh" @click="loadInitialData">
          Tải lại
        </button>
      </div>
    </header>

    <div
      class="workspace-body"
      :class="{
        'has-preview': selectedDocument !== null,
        'sidebar-collapsed': !desktopSidebarOpen,
        'is-resizing': isResizingPreview
      }"
    >
      <div
        v-if="mobileSidebarOpen"
        class="drawer-backdrop sidebar-backdrop"
        @click="mobileSidebarOpen = false"
      ></div>

      <aside
        class="left-column"
        :class="{
          'mobile-open': mobileSidebarOpen,
          'desktop-hidden': !desktopSidebarOpen
        }"
      >
        <div class="mobile-sidebar-header">
          <span>Thư mục</span>
          <button type="button" class="btn-close-preview" @click="mobileSidebarOpen = false">
            ✕
          </button>
        </div>
        <FolderTree
          :folders="folders"
          :selected-folder-id="activeView === 'library' ? selectedFolderId : '__none__'"
          :loading="foldersLoading"
          :error="foldersError"
          @select-folder="handleSelectFolder"
          @rename-folder="handleRenameFolder"
        />

        <div class="sidebar-tools">
          <div class="sidebar-section-label">Công cụ</div>
          <button
            type="button"
            class="sidebar-tool-btn"
            :class="{ active: activeView === 'converter' }"
            @click="openConverterView"
          >
            <span class="tool-badge">⇄</span>
            <span>Chuyển đổi PDF ⇄ DOCX</span>
          </button>
        </div>
      </aside>

      <main class="center-column">
        <ConverterPanel
          v-if="activeView === 'converter'"
          :documents="documents"
          :folders="folders"
          :current-folder-id="selectedFolderId"
          @back="activeView = 'library'"
          @converted-saved="handleConvertedSaved"
        />
        <template v-else>
        <div class="center-header">
          <nav class="breadcrumbs" aria-label="Đường dẫn thư mục">
            <template v-for="(crumb, index) in breadcrumbs" :key="`${crumb.id}-${index}`">
              <span v-if="index > 0" class="crumb-sep">/</span>
              <button
                type="button"
                class="crumb-btn"
                :class="{ current: index === breadcrumbs.length - 1 }"
                @click="handleSelectFolder(crumb.id)"
              >
                {{ crumb.label }}
              </button>
            </template>
          </nav>

          <div class="folder-title-row">
            <div class="folder-heading">
              <h2 class="folder-title">{{ currentFolderTitle }}</h2>
              <span class="folder-count">{{ filteredDocuments.length }} tài liệu</span>
            </div>

            <div class="toolbar-actions">
              <button
                v-if="checkedIds.length > 0"
                type="button"
                class="btn-danger-solid"
                @click="requestDeleteSelected"
              >
                Xóa đã chọn ({{ checkedIds.length }})
              </button>
              <button type="button" class="btn-outline-teal" @click="toggleCreateFolder">
                <svg class="btn-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
                  <path
                    d="M3 5.5A1.5 1.5 0 0 1 4.5 4h3.2l1.6 1.6h6.2A1.5 1.5 0 0 1 17 7.1v7.4a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-9Z"
                    stroke="currentColor"
                    stroke-width="1.5"
                  />
                  <path d="M10 8.5v4M8 10.5h4" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
                </svg>
                Tạo thư mục
              </button>
              <button
                type="button"
                class="btn-primary-teal"
                @click="uploadPanelRef?.openFilePicker()"
              >
                <svg class="btn-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
                  <path
                    d="M10 13V4.5m0 0L6.5 8M10 4.5 13.5 8M4 13.5V15a1.5 1.5 0 0 0 1.5 1.5h9A1.5 1.5 0 0 0 16 15v-1.5"
                    stroke="currentColor"
                    stroke-width="1.6"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                  />
                </svg>
                Tải tài liệu
              </button>
            </div>
          </div>

          <form
            v-if="showCreateFolder"
            class="create-folder-form"
            @submit.prevent="submitCreateFolder"
          >
            <input
              v-model="newFolderName"
              type="text"
              class="text-input"
              :placeholder="`Tên thư mục mới trong ${uploadTargetLabel}`"
              :disabled="creatingFolder"
              autofocus
            />
            <button type="submit" class="btn-primary-teal" :disabled="creatingFolder">
              {{ creatingFolder ? 'Đang tạo...' : 'Lưu' }}
            </button>
            <button
              type="button"
              class="btn-secondary"
              :disabled="creatingFolder"
              @click="showCreateFolder = false"
            >
              Hủy
            </button>
            <p v-if="createFolderError" class="form-error">{{ createFolderError }}</p>
          </form>
          <div v-if="pendingDelete" class="delete-confirm-bar">
            <span>Bạn có chắc muốn xóa vĩnh viễn {{ pendingDelete.label }}?</span>
            <div class="delete-confirm-actions">
              <button
                type="button"
                class="btn-danger-solid"
                :disabled="deleting"
                @click="confirmDelete"
              >
                {{ deleting ? 'Đang xóa...' : 'Xác nhận xóa' }}
              </button>
              <button
                type="button"
                class="btn-secondary"
                :disabled="deleting"
                @click="cancelDelete"
              >
                Hủy
              </button>
            </div>
            <p v-if="deleteError" class="form-error">{{ deleteError }}</p>
          </div>
        </div>

        <DocumentList
          :documents="filteredDocuments"
          :selected-document-id="selectedDocument?.id ?? null"
          :checked-ids="checkedIds"
          :loading="listLoading"
          :error="listError"
          :empty-message="emptyListMessage"
          @select-document="handleSelectDocument"
          @toggle-check="handleToggleCheck"
          @toggle-check-all="handleToggleCheckAll"
          @delete-document="requestDeleteSingle"
          @rename-document="handleRenameDocument"
        />

        <UploadPanel
          ref="uploadPanelRef"
          :target-folder-id="selectedFolderId"
          :target-folder-label="uploadTargetLabel"
          @uploaded="handleDocumentUploaded"
        />
        </template>
      </main>

      <div
        v-if="selectedDocument !== null"
        class="drawer-backdrop preview-backdrop"
        @click="closePreview"
      ></div>

      <div
        v-if="selectedDocument !== null"
        class="preview-resizer"
        role="separator"
        aria-orientation="vertical"
        aria-label="Kéo để thay đổi chiều rộng khung xem trước"
        title="Kéo để thay đổi chiều rộng (nhấp đúp để đặt lại)"
        @mousedown="startResizePreview"
        @touchstart="startResizePreview"
        @dblclick="resetPreviewWidth"
      ></div>

      <aside
        v-if="selectedDocument !== null"
        class="right-column"
        :style="rightColumnStyle"
      >
        <PreviewPane
          :document="selectedDocument"
          :folder-name="selectedDocFolderName"
          :highlight-query="searchQuery"
          @close="closePreview"
          @delete-document="requestDeleteSingle"
          @clear-search="searchQuery = ''"
          @document-updated="handleDocumentUpdated"
        />
      </aside>
    </div>
  </div>
</template>
