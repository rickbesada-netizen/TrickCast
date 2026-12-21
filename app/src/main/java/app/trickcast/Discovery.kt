package app.trickcast

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import kotlinx.coroutines.flow.MutableStateFlow
import java.net.Inet4Address

/** Finds Chromecast and AirPlay screens on the network while the app is open. All on the main thread. */
class Discovery(context: Context) {
    val devices = MutableStateFlow<List<Device>>(emptyList())

    private val nsd = context.getSystemService(NsdManager::class.java)
    private val lock = context.applicationContext.getSystemService(WifiManager::class.java)
        .createMulticastLock("trickcast").apply { setReferenceCounted(false) }
    private val main = Handler(Looper.getMainLooper())
    private val listeners = mutableListOf<NsdManager.DiscoveryListener>()
    private val found = LinkedHashMap<String, Device>()

    // Android resolves one service at a time and fails the rest, so they queue.
    private val waiting = ArrayDeque<Pair<Kind, NsdServiceInfo>>()
    private var resolving = false
    private var generation = 0

    fun start() {
        if (listeners.isNotEmpty()) return
        generation++
        lock.acquire()
        listen(Kind.CAST, "_googlecast._tcp")
        listen(Kind.AIRPLAY, "_airplay._tcp")
    }

    fun stop() {
        listeners.forEach { runCatching { nsd.stopServiceDiscovery(it) } }
        listeners.clear()
        waiting.clear()
        resolving = false
        generation++
        if (lock.isHeld) lock.release()
    }

    fun restart() {
        stop()
        found.clear()
        publish()
        main.postDelayed({ start() }, 300)
    }

    private fun publish() {
        devices.value = found.values.sortedWith(compareBy({ it.name.lowercase() }, { it.kind }))
    }

    private fun listen(kind: Kind, type: String) {
        val listener = object : NsdManager.DiscoveryListener {
            override fun onDiscoveryStarted(type: String) = Unit
            override fun onDiscoveryStopped(type: String) = Unit
            override fun onStartDiscoveryFailed(type: String, code: Int) = Unit
            override fun onStopDiscoveryFailed(type: String, code: Int) = Unit
            override fun onServiceFound(info: NsdServiceInfo) {
                main.post {
                    waiting.addLast(kind to info)
                    resolveNext()
                }
            }

            override fun onServiceLost(info: NsdServiceInfo) {
                main.post {
                    found.remove("$kind/${info.serviceName}")
                    publish()
                }
            }
        }
        listeners += listener
        runCatching { nsd.discoverServices(type, NsdManager.PROTOCOL_DNS_SD, listener) }
    }

    @Suppress("DEPRECATION")
    private fun resolveNext() {
        if (resolving) return
        val (kind, info) = waiting.removeFirstOrNull() ?: return
        resolving = true
        val mine = generation
        fun done(resolved: NsdServiceInfo?) = main.post {
            if (mine != generation) return@post
            resolved?.let { describe(kind, it) }?.let {
                found["$kind/${info.serviceName}"] = it
                publish()
            }
            resolving = false
            resolveNext()
        }
        runCatching {
            nsd.resolveService(info, object : NsdManager.ResolveListener {
                override fun onResolveFailed(info: NsdServiceInfo, code: Int) { done(null) }
                override fun onServiceResolved(info: NsdServiceInfo) { done(info) }
            })
        }.onFailure { done(null) }
    }

    @Suppress("DEPRECATION")
    private fun describe(kind: Kind, info: NsdServiceInfo): Device? {
        val address = if (Build.VERSION.SDK_INT >= 34) {
            info.hostAddresses.firstOrNull { it is Inet4Address } ?: info.hostAddresses.firstOrNull()
        } else info.host
        val host = address?.hostAddress ?: return null
        fun text(key: String) = info.attributes[key]?.let { String(it) }.orEmpty()
        return when (kind) {
            Kind.CAST -> {
                val abilities = text("ca").toIntOrNull()
                if (abilities != null && abilities and 1 == 0) return null // a speaker
                Device(kind, text("fn").ifEmpty { info.serviceName }, host, info.port, text("id"), text("md"))
            }
            else -> {
                val features = text("features").substringBefore(',').removePrefix("0x").toLongOrNull(16)
                if (text("model").startsWith("AudioAccessory")) return null // a HomePod
                if (features != null && features shr 7 and 1 == 0L) return null // no screen mirroring
                Device(kind, info.serviceName, host, info.port, text("deviceid"), text("model"))
            }
        }
    }
}
