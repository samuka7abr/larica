# Recorded routes

`routes.json` has the routes between the two restaurants of the catalog and 12
fixed customer points, both ways: 48 routes. The simulated drivers follow them.

The current file was recorded on 2026-12-30 from the OSRM demonstration server.

## Recording

```sh
make routes                                   # OSRM demonstration server
OSRM_URL=http://localhost:5000 make routes    # another server
```

It makes one request per second and writes the file only if every route was
found. The demonstration server is for non-commercial use only.

After recording, update the date above with `recorded_at`.

## Attribution and license

Recorded routes come from OSRM and are made from data © OpenStreetMap
contributors, available under the
[ODbL 1.0](https://opendatacommons.org/licenses/odbl/1-0/). See
<https://www.openstreetmap.org/copyright>.
