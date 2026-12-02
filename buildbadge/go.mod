// buildbadge is its own module, nested in the cats repository, so a project
// that imports it downloads this directory alone rather than all of cats, and
// takes on none of cats' requirements through minimal version selection. It
// needs nothing outside the standard library, so there is no require block.
//
// Versions are tags named buildbadge/vX.Y.Z (the directory prefix is how Go
// finds a nested module's versions). The go line is the real floor, not the
// toolchain cats uses: strings.Cut and debug.BuildInfo.Settings arrived in
// 1.18, and anything higher would force every importer's go line up with it.
module github.com/rohanthewiz/cats/buildbadge

go 1.18
