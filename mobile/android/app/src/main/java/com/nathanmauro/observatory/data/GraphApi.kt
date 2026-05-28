package com.nathanmauro.observatory.data

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request

class GraphApi(
    private val client: OkHttpClient = OkHttpClient(),
    private val json: Json = Json {
        ignoreUnknownKeys = true
    },
) {
    suspend fun root(baseUrl: String, limit: Int = 50): GraphExpansion = withContext(Dispatchers.IO) {
        val url = normalized(baseUrl).toHttpUrl().newBuilder()
            .addPathSegments("api/v1/graph/root")
            .addQueryParameter("limit", limit.toString())
            .build()
        decode(url.toString(), GraphExpansion.serializer())
    }

    suspend fun children(
        baseUrl: String,
        nodeId: String,
        limit: Int = 50,
        cursor: String = "",
    ): GraphExpansion = withContext(Dispatchers.IO) {
        val builder = normalized(baseUrl).toHttpUrl().newBuilder()
            .addPathSegments("api/v1/graph/nodes")
            .addPathSegment(nodeId)
            .addPathSegment("children")
            .addQueryParameter("limit", limit.toString())
        if (cursor.isNotBlank()) {
            builder.addQueryParameter("cursor", cursor)
        }
        decode(builder.build().toString(), GraphExpansion.serializer())
    }

    suspend fun search(baseUrl: String, query: String, limit: Int = 30): List<GraphNode> =
        withContext(Dispatchers.IO) {
            val url = normalized(baseUrl).toHttpUrl().newBuilder()
                .addPathSegments("api/v1/graph/search")
                .addQueryParameter("q", query)
                .addQueryParameter("limit", limit.toString())
                .build()
            decode(url.toString(), ListSerializer(GraphNode.serializer()))
        }

    private fun normalized(baseUrl: String): String {
        return if (baseUrl.endsWith("/")) baseUrl else "$baseUrl/"
    }

    private fun <T> decode(url: String, serializer: kotlinx.serialization.KSerializer<T>): T {
        val request = Request.Builder().url(url).get().build()
        client.newCall(request).execute().use { response ->
            val body = response.body.string()
            if (!response.isSuccessful) {
                throw IllegalStateException("HTTP ${response.code}: ${body.ifBlank { response.message }}")
            }
            return json.decodeFromString(serializer, body)
        }
    }
}
