package io.github.s7r4ng3.refconnect

/** A D-STAR reflector family; mirrors reflectorTypes in internal/ui/connectpanel.go. */
data class Family(val prefix: String, val protocol: String, val port: Int, val domain: String) {
    /** "REF" + "001" -> "ref001.dstargateway.org"; "" when the family has no common domain. */
    fun defaultHost(number: String): String =
        if (domain.isEmpty() || number.isBlank()) "" else "${prefix.lowercase()}${number.trim().lowercase()}.$domain"
}

object Reflectors {
    val families = listOf(
        Family("REF", "DPlus", 20001, "dstargateway.org"),
        Family("XRF", "DExtra", 30001, "openquad.net"),
        Family("XLX", "DExtra", 30001, ""),
        Family("DCS", "DCS", 30051, "xreflector.net"),
        // URF reflectors (urfd) take DExtra like XLX; they share no DNS domain.
        Family("URF", "DExtra", 30001, ""),
    )

    fun family(prefix: String): Family = families.firstOrNull { it.prefix == prefix } ?: families[0]

    /** Protocols a repeater gateway accepts from clients, DPlus first (connectpanel.go). */
    val repeaterProtocols = listOf("DPlus" to 20001, "DExtra" to 30001, "DCS" to 30051)

    fun repeaterPort(protocol: String): Int =
        repeaterProtocols.firstOrNull { it.first == protocol }?.second ?: 20001

    val modules = ('A'..'Z').map { it.toString() }
}
