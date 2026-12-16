package io.github.s7r4ng3.refconnect

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle

// Quality colours, as on the desktop: green, yellow, orange, red.
private val QualityGood = Color(0xFF43A047)
private val QualityFair = Color(0xFFF2C01E)
private val QualityPoor = Color(0xFFFF9800)
private val QualityBad = Color(0xFFE53935)

private fun qualityColor(q: Int): Color = when (q) {
    1 -> QualityGood
    2 -> QualityFair
    3 -> QualityPoor
    else -> QualityBad
}

/** Loss at the top of the graph (10%, the Bad threshold); higher is clipped. */
private const val GRAPH_SCALE = 0.10f

/** Loss rates marked across the graph: the Poor and Bad thresholds. */
private val graphLines = listOf(0.03f to "3%", 0.10f to "10%")

/**
 * The link quality indicator under the link status: a dot in the quality's
 * colour, the quality, and the numbers behind it. Tapping it shows the last
 * 5 minutes' packet loss (the desktop shows it on hover). Hidden while
 * there's no link to measure.
 */
@Composable
fun LinkHealth() {
    val stats by Core.linkStats.collectAsStateWithLifecycle()
    var expanded by rememberSaveable { mutableStateOf(false) }
    if (stats.quality == 0) return
    Column {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier
                .fillMaxWidth()
                .clickable(
                    role = Role.Button,
                    onClickLabel = if (expanded) "Hide the packet loss graph" else "Show the packet loss graph",
                ) { expanded = !expanded }
                .padding(vertical = 2.dp),
        ) {
            Box(Modifier.size(10.dp).background(qualityColor(stats.quality), CircleShape))
            Spacer(Modifier.width(8.dp))
            Text(
                stats.label, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Bold,
            )
            Spacer(Modifier.width(8.dp))
            Text(
                stats.summary, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.weight(1f),
            )
        }
        AnimatedVisibility(expanded) { LossGraph(stats.history) }
    }
}

/**
 * A bar per 10 s of the last 5 minutes' packet loss, in the quality colours
 * on a fixed 0–10% scale. Bars from too few packets to trust (an idle
 * link's keepalives) are faded: one lost keepalive among a handful is a big
 * percentage of very little.
 */
@Composable
private fun LossGraph(history: List<LossBin>) {
    val measurer = rememberTextMeasurer()
    val small = MaterialTheme.typography.labelSmall
    val faint = MaterialTheme.colorScheme.onSurfaceVariant
    val gridColor = MaterialTheme.colorScheme.outlineVariant
    val worst = history.filter { it.expected > 0 }.maxOfOrNull { it.loss }
    val labelPad = 6.dp
    // The plot starts right of its widest loss label; "5 min ago" lines up with it.
    val labelW = with(LocalDensity.current) {
        graphLines.maxOf { (_, text) -> measurer.measure(text, small).size.width }.toDp() + labelPad
    }
    Column(Modifier.padding(top = 8.dp)) {
        Text("Packet loss · last 5 minutes", style = MaterialTheme.typography.labelMedium)
        Canvas(
            Modifier
                .fillMaxWidth()
                .height(72.dp)
                .padding(top = 6.dp)
                .semantics {
                    contentDescription = if (worst == null) {
                        "Packet loss graph: no packets yet"
                    } else {
                        "Packet loss graph: worst 10 seconds lost %.1f%%".format(worst * 100)
                    }
                },
        ) {
            val labels = graphLines.map { (_, text) -> measurer.measure(text, small.copy(color = faint)) }
            val plotX = labelW.toPx()
            val head = labels[0].size.height / 2f // room for the top line's label
            val plotH = size.height - head
            val y = { loss: Float -> head + plotH * (1 - (loss / GRAPH_SCALE).coerceAtMost(1f)) }

            graphLines.forEachIndexed { i, (loss, _) ->
                val ly = y(loss)
                drawLine(gridColor, Offset(plotX, ly), Offset(size.width, ly), strokeWidth = 1.dp.toPx())
                val t = labels[i]
                drawText(t, topLeft = Offset(plotX - labelPad.toPx() - t.size.width, ly - t.size.height / 2f))
            }

            if (history.isEmpty()) return@Canvas
            val gap = 2.dp.toPx()
            val slot = (size.width - plotX) / history.size
            val barW = (slot - gap).coerceAtLeast(1f)
            val bottom = size.height
            history.forEachIndexed { i, b ->
                if (b.expected == 0) return@forEachIndexed // no data: before the link, or nothing received
                val c = qualityColor(b.quality)
                val top = minOf(y(b.loss), bottom - 2.dp.toPx()) // a sliver for no loss
                drawRect(
                    color = if (b.sparse) c.copy(alpha = 0.4f) else c,
                    topLeft = Offset(plotX + i * slot, top),
                    size = Size(barW, bottom - top),
                )
            }
        }
        Row(Modifier.fillMaxWidth().padding(top = 2.dp)) {
            Text("5 min ago", style = small, color = faint, modifier = Modifier.padding(start = labelW).weight(1f))
            Text("now", style = small, color = faint)
        }
    }
}
