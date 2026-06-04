package com.nathanmauro.observatory.ui

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.nathanmauro.observatory.data.GraphApi
import com.nathanmauro.observatory.data.GraphChild
import com.nathanmauro.observatory.data.GraphNode
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

private const val DefaultServerUrl = "http://10.0.2.2:3284"

data class TreeRow(
    val node: GraphNode,
    val depth: Int,
    val relation: String = "",
)

data class GraphUiState(
    val serverUrl: String = DefaultServerUrl,
    val connected: Boolean = false,
    val loading: Boolean = false,
    val loadingNodeId: String = "",
    val searchLoading: Boolean = false,
    val error: String = "",
    val root: GraphNode? = null,
    val rows: List<TreeRow> = emptyList(),
    val expandedIds: Set<String> = emptySet(),
    val childrenByNode: Map<String, List<GraphChild>> = emptyMap(),
    val selectedNode: GraphNode? = null,
    val query: String = "",
    val searchResults: List<GraphNode> = emptyList(),
    val recentNodes: List<GraphNode> = emptyList(),
)

class GraphViewModel(
    private val api: GraphApi = GraphApi(),
) : ViewModel() {
    private val _state = MutableStateFlow(GraphUiState())
    val state: StateFlow<GraphUiState> = _state

    fun setServerUrl(url: String) {
        _state.update { it.copy(serverUrl = url, error = "") }
    }

    fun connect() {
        val baseUrl = state.value.serverUrl.trim()
        if (baseUrl.isBlank()) {
            _state.update { it.copy(error = "Server URL is required") }
            return
        }
        viewModelScope.launch {
            _state.update { it.copy(loading = true, error = "") }
            runCatching { api.root(baseUrl) }
                .onSuccess { expansion ->
                    val childrenByNode = mapOf(expansion.root.id to expansion.children)
                    val expanded = setOf(expansion.root.id)
                    _state.update {
                        it.copy(
                            connected = true,
                            loading = false,
                            root = expansion.root,
                            childrenByNode = childrenByNode,
                            expandedIds = expanded,
                            rows = buildRows(expansion.root, childrenByNode, expanded),
                            error = "",
                        )
                    }
                }
                .onFailure { error ->
                    _state.update {
                        it.copy(
                            connected = false,
                            loading = false,
                            error = error.message ?: "Unable to connect",
                        )
                    }
                }
        }
    }

    fun refresh() {
        connect()
    }

    fun toggle(node: GraphNode) {
        if (!node.hasChildren) {
            select(node)
            return
        }

        val current = state.value
        if (node.id in current.expandedIds) {
            val expanded = current.expandedIds - node.id
            val root = current.root ?: return
            _state.update { it.copy(expandedIds = expanded, rows = buildRows(root, it.childrenByNode, expanded)) }
            return
        }

        if (current.childrenByNode.containsKey(node.id)) {
            val expanded = current.expandedIds + node.id
            val root = current.root ?: return
            _state.update { it.copy(expandedIds = expanded, rows = buildRows(root, it.childrenByNode, expanded)) }
            return
        }

        viewModelScope.launch {
            _state.update { it.copy(loadingNodeId = node.id, error = "") }
            runCatching { api.children(state.value.serverUrl.trim(), node.id) }
                .onSuccess { expansion ->
                    _state.update {
                        val root = it.root ?: expansion.root
                        val childrenByNode = it.childrenByNode + (node.id to expansion.children)
                        val expanded = it.expandedIds + node.id
                        it.copy(
                            loadingNodeId = "",
                            childrenByNode = childrenByNode,
                            expandedIds = expanded,
                            rows = buildRows(root, childrenByNode, expanded),
                            error = "",
                        )
                    }
                }
                .onFailure { error ->
                    _state.update {
                        it.copy(
                            loadingNodeId = "",
                            error = error.message ?: "Unable to expand ${node.label}",
                        )
                    }
                }
        }
    }

    fun select(node: GraphNode?) {
        _state.update { current ->
            if (node == null) {
                current.copy(selectedNode = null)
            } else {
                val recent = (listOf(node) + current.recentNodes.filterNot { it.id == node.id }).take(8)
                current.copy(selectedNode = node, recentNodes = recent)
            }
        }
    }

    fun setQuery(query: String) {
        _state.update { it.copy(query = query) }
    }

    fun search() {
        val query = state.value.query.trim()
        if (query.isBlank()) {
            _state.update { it.copy(searchResults = emptyList(), searchLoading = false) }
            return
        }

        viewModelScope.launch {
            _state.update { it.copy(searchLoading = true, error = "") }
            runCatching { api.search(state.value.serverUrl.trim(), query) }
                .onSuccess { results ->
                    _state.update { it.copy(searchLoading = false, searchResults = results, error = "") }
                }
                .onFailure { error ->
                    _state.update {
                        it.copy(
                            searchLoading = false,
                            searchResults = emptyList(),
                            error = error.message ?: "Search failed",
                        )
                    }
                }
        }
    }

    fun clearSearch() {
        _state.update { it.copy(query = "", searchResults = emptyList(), searchLoading = false) }
    }

    fun openSearchResult(node: GraphNode) {
        select(node)
        _state.update { it.copy(query = "", searchResults = emptyList(), searchLoading = false) }
    }
}

private fun buildRows(
    root: GraphNode,
    childrenByNode: Map<String, List<GraphChild>>,
    expandedIds: Set<String>,
): List<TreeRow> {
    val rows = mutableListOf(TreeRow(root, 0))

    fun visit(node: GraphNode, depth: Int) {
        if (node.id !in expandedIds) {
            return
        }
        childrenByNode[node.id].orEmpty().forEach { child ->
            rows += TreeRow(child.node, depth + 1, child.edge.relation)
            visit(child.node, depth + 1)
        }
    }

    visit(root, 0)
    return rows
}
