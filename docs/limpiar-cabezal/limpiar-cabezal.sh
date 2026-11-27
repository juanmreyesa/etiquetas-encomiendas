#!/bin/sh
# Corre en el HOST (root), disparado por limpiar-cabezal.path cuando la app
# deja data/limpiar-cabezal. Pausa la cola para que ningún job se corte
# cuando la impresora reenumera el USB durante la limpieza.
FLAG=/opt/etiquetas/data/limpiar-cabezal
STAMP=/var/lib/limpiar-cabezal.last
Q=Epson_L3210
export LC_ALL=C  # el grep de "is idle" depende del idioma de lpstat
rm -f "$FLAG"
# máx 1 limpieza cada 10 min: cada ciclo tira tinta al pad (doble toque en el celular)
if [ -f "$STAMP" ] && [ $(( $(date +%s) - $(stat -c %Y "$STAMP") )) -lt 600 ]; then
  echo "limpieza reciente, se ignora"; exit 0
fi
touch "$STAMP"
# cupsdisable sin --hold CORTA el job en curso a mitad de hoja: esperar a que
# termine la etiqueta que se esté imprimiendo (máx 5 min)
for i in $(seq 60); do lpstat -p "$Q" | grep -q 'is idle' && break; sleep 5; done
cupsdisable "$Q"
escpr-maint clean
sleep 90
for i in $(seq 40); do [ -e /dev/usb/lp0 ] && break; sleep 3; done
cupsenable "$Q"
