package com.nathanmauro.observatory.data

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class GraphNode(
    val id: String,
    val kind: String,
    val label: String,
    val subtitle: String = "",
    val preview: String = "",
    @SerialName("agent_id")
    val agentId: String = "",
    @SerialName("agent_type")
    val agentType: String = "",
    @SerialName("source_path")
    val sourcePath: String = "",
    @SerialName("target_id")
    val targetId: String = "",
    @SerialName("updated_at")
    val updatedAt: String = "",
    @SerialName("has_children")
    val hasChildren: Boolean = false,
)

@Serializable
data class GraphEdge(
    val from: String,
    val to: String,
    val relation: String,
    val weight: Double = 0.0,
)

@Serializable
data class GraphChild(
    val node: GraphNode,
    val edge: GraphEdge,
)

@Serializable
data class GraphExpansion(
    val root: GraphNode,
    val children: List<GraphChild> = emptyList(),
    @SerialName("next_cursor")
    val nextCursor: String = "",
)
