# Recorded routes

`routes.json` has the routes between the two restaurants of the catalog and 12
fixed customer points, both ways: 48 routes. The simulated drivers follow them.

**The current file is synthetic** (written on 2026-12-28): each route is two
straight segments made up for this repository. It follows no street and has no
data from OpenStreetMap. It has to be replaced by a real recording.

## Recording

```sh
make routes                                   # OSRM demonstration server
OSRM_URL=http://localhost:5000 make routes    # another server
```

It makes one request per second and writes the file only if every route was
found. The demonstration server is for non-commercial use only.

After recording, replace the "synthetic" paragraph above with the date in
`recorded_at`.

## Attribution and license

Recorded routes come from OSRM and are made from data © OpenStreetMap
contributors, available under the
[ODbL 1.0](https://opendatacommons.org/licenses/odbl/1-0/). See
<https://www.openstreetmap.org/copyright>.
