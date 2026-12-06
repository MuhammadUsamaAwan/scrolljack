// Package wabbajack reads .wabbajack files (a zip containing a "modlist" JSON
// document plus inline data blobs) and turns them into a guide-friendly index.
package wabbajack

// Modlist mirrors the subset of the Wabbajack "modlist" JSON we use.
type Modlist struct {
	Name             string      `json:"Name"`
	Author           string      `json:"Author"`
	Description      string      `json:"Description"`
	GameType         string      `json:"GameType"`
	Image            string      `json:"Image"`
	Readme           string      `json:"Readme"`
	Website          string      `json:"Website"`
	Version          string      `json:"Version"`
	WabbajackVersion string      `json:"WabbajackVersion"`
	IsNSFW           bool        `json:"IsNSFW"`
	Archives         []Archive   `json:"Archives"`
	Directives       []Directive `json:"Directives"`
}

type Archive struct {
	Hash  string        `json:"Hash"`
	Meta  string        `json:"Meta"`
	Name  string        `json:"Name"`
	Size  int64         `json:"Size"`
	State *ArchiveState `json:"State,omitempty"`
}

// ArchiveState is the union of all downloader states we care about.
// Unknown fields are ignored.
type ArchiveState struct {
	Type        string  `json:"$type"`
	URL         *string `json:"Url,omitempty"`
	IPS4URL     *string `json:"IPS4Url,omitempty"` // LoversLab, VectorPlexus
	FullURL     *string `json:"FullURL,omitempty"` // TESAlliance
	Prompt      *string `json:"Prompt,omitempty"`
	ID          *string `json:"Id,omitempty"`
	Author      *string `json:"Author,omitempty"`
	Description *string `json:"Description,omitempty"`
	Name        *string `json:"Name,omitempty"`
	Version     *string `json:"Version,omitempty"`
	ImageURL    *string `json:"ImageURL,omitempty"`
	GameName    *string `json:"GameName,omitempty"`
	ModID       *int64  `json:"ModID,omitempty"`
	FileID      *int64  `json:"FileID,omitempty"`
	Game        *string `json:"Game,omitempty"`
	GameFile    *string `json:"GameFile,omitempty"`
	GameVersion *string `json:"GameVersion,omitempty"`
	IsNSFW      *bool   `json:"IsNSFW,omitempty"`
}

type Directive struct {
	Type            string      `json:"$type"`
	Hash            string      `json:"Hash"`
	Size            int64       `json:"Size"`
	To              string      `json:"To"`
	SourceDataID    *string     `json:"SourceDataID,omitempty"`
	ArchiveHashPath []string    `json:"ArchiveHashPath,omitempty"`
	FromHash        *string     `json:"FromHash,omitempty"`
	PatchID         *string     `json:"PatchID,omitempty"`
	TempID          *string     `json:"TempID,omitempty"`
	ImageState      *ImageState `json:"ImageState,omitempty"`
	FileStates      []FileState `json:"FileStates,omitempty"`
}

// ImageState describes the texture a TransformedTexture is converted to.
type ImageState struct {
	Width     int    `json:"Width"`
	Height    int    `json:"Height"`
	Format    string `json:"Format"`
	MipLevels int    `json:"MipLevels"`
}

type FileState struct {
	Path string `json:"Path"`
}

// Directive types.
const (
	FromArchive        = "FromArchive"
	PatchedFromArchive = "PatchedFromArchive"
	InlineFile         = "InlineFile"
	RemappedInlineFile = "RemappedInlineFile"
	CreateBSA          = "CreateBSA"
	TransformedTexture = "TransformedTexture"
	MergedPatch        = "MergedPatch"
)
