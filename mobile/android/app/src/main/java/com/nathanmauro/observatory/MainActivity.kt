package com.nathanmauro.observatory

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import com.nathanmauro.observatory.ui.GraphScreen

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            AgentObservatoryTheme {
                GraphScreen()
            }
        }
    }
}

@Composable
fun AgentObservatoryTheme(content: @Composable () -> Unit) {
    val colors = lightColorScheme(
        primary = Color(0xFF126B68),
        onPrimary = Color.White,
        secondary = Color(0xFF6B5C16),
        tertiary = Color(0xFF7A4D7F),
        background = Color(0xFFF8F7F2),
        onBackground = Color(0xFF1E1E1A),
        surface = Color(0xFFFFFEFA),
        onSurface = Color(0xFF1E1E1A),
        surfaceVariant = Color(0xFFE6E0D4),
        onSurfaceVariant = Color(0xFF4C4A43),
        error = Color(0xFF9A3412),
    )
    MaterialTheme(
        colorScheme = colors,
        content = content,
    )
}
