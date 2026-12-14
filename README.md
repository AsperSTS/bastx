<div align="center">

# bastX

**Monitor TUI ligero en Go para VPS Linux.** Usa unos 10 MB de RAM y no deja procesos al cerrarlo.

![Go](https://img.shields.io/badge/Go-TUI-00ADD8?logo=go&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-VPS-FCC624?logo=linux&logoColor=black)
![Licencia](https://img.shields.io/badge/licencia-MIT-blue)

<img src="screenshots/resumen.png" width="92%" alt="Resumen de bastX con datos demo">

<table>
  <tr>
    <td width="33%"><img src="screenshots/sistema.png" alt="Sistema"></td>
    <td width="33%"><img src="screenshots/servicios.png" alt="Servicios"></td>
    <td width="33%"><img src="screenshots/datos.png" alt="Datos SQLite"></td>
  </tr>
</table>

<sub>Capturas con datos simulados.</sub>

</div>

Vigila en una sola pantalla tus servicios `systemd`, el sistema, los logs y las bases SQLite, sin agentes ni dependencias externas.

## Características

| Pestaña | Qué muestra |
|---|---|
| `1 Resumen` | CPU, RAM, swap y disco, servicios, salud SQLite y logs en vivo |
| `2 Sistema` | Sparkline de CPU, carga, tráfico RX/TX y procesos ordenables |
| `3 Servicios` | Unidades `systemd`, latencia de `/health`, sockets y seguridad (UFW, SSH, Fail2Ban, parches) |
| `4 Logs` | Stream de `journalctl` con filtros por fuente, nivel y búsqueda |
| `5 Datos` | Inspección **solo lectura** de `.db`/`.wal` y `PRAGMA quick_check` bajo demanda |

Los secretos (`token=`, `password=`) y las IPs de intentos de acceso se ocultan en los logs.

## Instalación

Requiere la versión de Go indicada en `go.mod`.

```bash
make demo          # vista previa local con datos simulados
make build-linux   # binario estático linux/amd64 en bin/
```

En el servidor:

```bash
sudo ./bastx       # sudo para leer /var/lib/* y el journal completo
```

## Configuración

Los servicios, rutas de bases de datos y unidades de log se definen en
[`internal/config/config.go`](internal/config/config.go). Edita los valores por defecto (`webapp`, `api`) para tus servicios.

## Pruebas

```bash
make test
```

## Hoja de ruta

- Acción `k Kill` con confirmación explícita.
- Exportar un snapshot de diagnóstico.

## Licencia

[MIT](LICENSE)
