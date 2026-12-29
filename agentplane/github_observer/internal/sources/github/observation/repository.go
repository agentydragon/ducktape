package observation

// Repository is a repository by the numeric ID that survives a rename, with the name last seen for it.
type Repository struct {
	ID   int64
	Name string
}

// HeadRevision pairs a subject's observed commit with the subscribed repository.
type HeadRevision struct {
	Repository Repository
	SHA        string
}
